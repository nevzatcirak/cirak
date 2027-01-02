# MCP contracts: proposed v0.1 and implemented H2 subset

> **Names (Cirak, ADR-026 S1).** The product is now called Cirak: the daemon is `cmd/cirak`, the binary `cirak`, and every Cirak environment variable is `CIRAK_*` (except `OPENCODE_*` and `CREDENTIALS_DIRECTORY`, which keep their names: ADR-026 section 2.1) (this text uses the new names). The legacy `BRIDGE_*` names are still read until v0.2.0, with one warning per variable that never prints a value; a `CIRAK_X` and a `BRIDGE_X` set to different values refuse to start, naming both variables; an empty value counts as unset on both sides. See `docs/adr/ADR-026-cirak-name-and-distribution.md` section 2.3. Host names, paths and unit names (`harness-bridge-*`, `/etc/harness-bridge`, `/opt/harness-bridge-test`) are unchanged.

Common rules: tool input objects have `additionalProperties:false`; all IDs are strings; session_id must use `opencode:<native-id>` in final production interface; maximum prompt length 32 KiB; page size max 100; structured tool errors must contain `{code,message,retryable,execution_id?}`; authenticated principal is taken from validated transport identity, never tool arguments.

## Input JSON Schema

```json
{
  "$defs": {
    "sessionId": {"type":"string","pattern":"^opencode:[A-Za-z0-9_-]+$"},
    "executionId": {"type":"string","minLength":1},
    "idempotencyKey": {"type":"string","minLength":8,"maxLength":128}
  },
  "tools": {
    "list_sessions": {"type":"object","properties":{"limit":{"type":"integer","minimum":1,"maximum":100},"cursor":{"type":"string"}},"additionalProperties":false},
    "get_session": {"type":"object","properties":{"session_id":{"$ref":"#/$defs/sessionId"}},"required":["session_id"],"additionalProperties":false},
    "read_session_history": {"type":"object","properties":{"session_id":{"$ref":"#/$defs/sessionId"},"limit":{"type":"integer","minimum":1,"maximum":200,"default":5},"before":{"type":"string"},"parts":{"enum":["text_only","all"],"default":"text_only"}},"required":["session_id"],"additionalProperties":false},
    "send_prompt": {"type":"object","properties":{"session_id":{"$ref":"#/$defs/sessionId"},"prompt":{"type":"string","minLength":1,"maxLength":32768},"idempotency_key":{"$ref":"#/$defs/idempotencyKey"},"model":{"type":"string","maxLength":128,"anyOf":[{"pattern":"^[A-Za-z0-9][A-Za-z0-9._:@+-]*/[A-Za-z0-9][A-Za-z0-9._:@+/-]*$"},{"pattern":"^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$"}]},"agent":{"type":"string","maxLength":64,"pattern":"^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$"}},"required":["session_id","prompt","idempotency_key"],"additionalProperties":false},
    "get_execution_status": {"type":"object","properties":{"execution_id":{"$ref":"#/$defs/executionId"}},"required":["execution_id"],"additionalProperties":false},
    "get_execution_result": {"type":"object","properties":{"execution_id":{"$ref":"#/$defs/executionId"},"view":{"enum":["summary","final_text","full"],"default":"summary"},"max_bytes":{"type":"integer","minimum":8192,"maximum":65536,"default":16384},"cursor":{"type":"string","maxLength":512}},"required":["execution_id"],"additionalProperties":false},
    "interrupt_execution": {"type":"object","properties":{"execution_id":{"$ref":"#/$defs/executionId"},"reason":{"type":"string","maxLength":1024}},"required":["execution_id"],"additionalProperties":false},
    "wait_execution": {"type":"object","properties":{"execution_id":{"$ref":"#/$defs/executionId"},"timeout_s":{"type":"integer","minimum":1,"maximum":25,"default":25},"until":{"enum":["terminal","attention"],"default":"attention"}},"required":["execution_id"],"additionalProperties":false}
  }
}
```

## Output JSON Schema (shared definitions)

```json
{
  "$defs": {
    "session": {"type":"object","required":["session_id","native_id","harness","directory","state"],"properties":{"session_id":{"type":"string"},"native_id":{"type":"string"},"harness":{"const":"opencode"},"directory":{"type":"string"},"title":{"type":"string"},"state":{"enum":["idle","running","waiting_for_permission","unknown"]}},"additionalProperties":true},
    "execution": {"type":"object","required":["execution_id","session_id","state","started_at","updated_at"],"properties":{"execution_id":{"type":"string"},"session_id":{"type":"string"},"message_id":{"type":"string"},"model":{"type":"string"},"agent":{"type":"string"},"state":{"enum":["submitting","running","waiting_for_permission","completed","failed","interrupted","unknown"]},"started_at":{"type":"string","format":"date-time"},"updated_at":{"type":"string","format":"date-time"},"error":{"type":"string"}},"additionalProperties":true},
    "message": {"type":"object","required":["message_id","role","parts"],"properties":{"message_id":{"type":"string"},"role":{"type":"string"},"parts":{"type":"array","items":{}}}},
    "error": {"type":"object","required":["code","message","retryable"],"properties":{"code":{"enum":["UNAUTHORIZED","FORBIDDEN","NOT_FOUND","SESSION_BUSY","IDEMPOTENCY_CONFLICT","INVALID_INPUT","MODEL_NOT_ALLOWED","AGENT_NOT_ALLOWED","MODEL_UNAVAILABLE","AGENT_UNAVAILABLE","UPSTREAM_TIMEOUT","UNKNOWN_OUTCOME","UPSTREAM_FAILURE","BUSY_WAIT","CONFLICT"]},"message":{"type":"string"},"retryable":{"type":"boolean"},"execution_id":{"type":"string"},"attempt_id":{"type":"string"},"attempt":{"type":"integer"},"reason":{"type":"string"}}}
  },
  "outputs": {
    "list_sessions": {"type":"object","required":["sessions"],"properties":{"sessions":{"type":"array","items":{"$ref":"#/$defs/session"}},"next_cursor":{"type":"string"}}},
    "get_session": {"$ref":"#/$defs/session"},
    "read_session_history": {"type":"object","required":["messages"],"properties":{"messages":{"type":"array","items":{"$ref":"#/$defs/message"}},"next_cursor":{"type":"string"}}},
    "send_prompt": {"$ref":"#/$defs/execution"},
    "get_execution_status": {"$ref":"#/$defs/execution"},
    "get_execution_result": {"type":"object","required":["execution","view","messages","messages_omitted","untrusted","truncated","bytes"],"properties":{"execution":{"$ref":"#/$defs/execution"},"view":{"enum":["summary","final_text","full"]},"summary":{"type":"object","description":"summary and final_text views only: state, final_text, diff_stat, tool_calls, errors, cost, message_count (ADR-034 S2)"},"messages":{"type":"array","items":{"$ref":"#/$defs/message"}},"messages_omitted":{"type":"boolean"},"untrusted":{"type":"boolean"},"next_cursor":{"type":"string"},"truncated":{"type":"boolean"},"bytes":{"type":"integer"},"diff":{"type":"array","items":{}},"evidence":{"type":"array","items":{}}}},
    "interrupt_execution": {"$ref":"#/$defs/execution"},
    "wait_execution": {"type":"object","required":["execution","wait"],"properties":{"execution":{"$ref":"#/$defs/execution"},"wait":{"type":"object","required":["reason","waited_ms"],"properties":{"reason":{"enum":["terminal","attention","timeout"]},"attention":{"enum":["permission","stall","unresolved","unknown"]},"waited_ms":{"type":"integer","minimum":0}},"additionalProperties":false}},"additionalProperties":false}
  }
}
```

Important: these are design contracts, not a claim that every field, pagination feature or schema is implemented by the bootstrap. Output errors and limits still require enforcement in production.
## H1 implemented subset

H1 keeps the seven bootstrap tools with strict argument parsing. List/history
return `{sessions:[...]}` and `{messages:[...]}`. Session metadata contains
`session_id`, `native_id`, `harness`, `directory`, `title`, and `state`
(H1–H3: conservatively `unknown`; from H4-A see "Session state and the Bridge
guard" below; execution state is separate). Execution IDs and message IDs are
separate; execution `session_id` is always `opencode:<native-id>`. Status/result
reads are snapshots of a background monitor. Result messages include only the
submitted user message and assistant messages whose native session and parent ID
match; they may include intermediate tool-call messages.

Tool failures contain a JSON error envelope in the text content with `isError`.
Native response bodies are not copied into generic errors. HTTP transport auth
failures are HTTP 401. No cursor/limit/reason arguments are advertised by this
subset: supplying unknown fields fails parsing. History responses have an 8 MiB
bound; pagination remains deferred. Interruption is explicit and acknowledgement
does not itself mark an execution interrupted. See `H1_EVIDENCE.md` for lifecycle,
idempotency, timeout and restart semantics and successful live-test evidence.


## H2 implemented MCP contract (v0.2)

This section supersedes the bootstrap transport described above. The earlier
pagination/normalized-message schemas remain proposals, not advertised features.
`tools/list` is the executable source for the implemented JSON Schemas, generated
from Go structs in `internal/mcp/tools.go` and existing execution/native DTOs.

| Tool | Required input fields | Success structuredContent |
|---|---|---|
| list_sessions | none (empty object) | `{sessions: Session[], unavailable?: [{part, reason}]}` (G2-CAT: a harness part left out of the list, `opencode_sessions` or `claude_sessions`, with `upstream_unavailable`, `timeout` or `error`; absent when every part was read) |
| get_session | session_id | `Session` |
| read_session_history | session_id, optional limit (1–200, default 5), before, parts (`text_only` default, `all`) | `{messages: NativeMessage[], next_cursor?}` (text_only parts by default) |
| send_prompt | session_id, prompt, idempotency_key, optional model/agent (model is `provider/model` for `opencode:` and an alias/full name for `claudecode:`; a `provider/model` value for `claudecode:` is rejected server-side; agent is OpenCode-only and is refused for `claudecode:`) | `Execution` |
| get_execution_status | execution_id | `Execution` |
| get_execution_result | execution_id, optional view (`summary` default, `final_text`, `full`), optional max_bytes (8192 to 65536, default 16384), optional cursor (`full` only) | `{execution, view, summary?, messages, messages_omitted, untrusted, next_cursor?, truncated, bytes}` |

**`get_execution_result` views (ADR-034 S2, D53; a contract change).** The default is the bounded `summary`; the whole transcript is the opt-in `full` view.
- `summary` (default): at most 16 KiB of **marshaled** JSON, measured and never estimated (`bytes` is the marshaled size), whatever `max_bytes` says (a smaller
  `max_bytes` lowers the cap, a larger one never raises it). It carries `state`, `started_at`, `updated_at`, `ended_at`, `error`, `final_text` (the last completed assistant
  message, each text part cut at 8 KiB and the whole at 8 KiB, with `truncated` and the exact `dropped_bytes`, plus the source message id), `diff_stat` (`computed`, file count,
  additions, deletions, read from the user prompt's `info.summary.diffs`; never a patch; `computed: false` means not computed, not "no changes"), `tool_calls` (`[{tool, status, count}]`
  parsed from the parts, at most 32 entries and `tool_calls_more`; no input, output, title, path or time), `errors` (the closed fields of the execution record plus only the NAME of the correlated
  assistant error and its finish reason, never provider text), `cost` (`cost_usd_reported` when the harness declares it; token counts only from declared `step-finish` parts; omitted when absent, never
  estimated) and `message_count`. If the response would exceed the cap, `tool_calls` entries are dropped first, then the final text is truncated, then the optional detail; `truncated` says so. `messages` is
  `[]` and `messages_omitted` is `true`, so an empty list is never read as "no output".
- `final_text`: only the final text (up to 16 KiB, the same part cut) and the execution identity.
- Claude Code (tasks #1512, #1524): the final text is the main agent's last assistant text block with the text blocks directly before it (a sub-agent's text is
  never the answer). Without one, `summary.final_text_absent` says why, a closed word: `no_assistant_text` (the run's records hold no assistant text of the main
  agent) or `assistant_text_truncated` (the last assistant block was over the record cap and only its truncated marker is kept). It is omitted for OpenCode.
- `full`: the captured messages (the previous behaviour of this tool) in pages whose marshaled size is at most `max_bytes`. A message is atomic: a message too large for any page is replaced by a marker part
  (`{"type":"omitted","reason":"message_too_large","bytes":N}`) so the cursor always advances. `next_cursor` is opaque (at most 512 bytes), bound to the execution, the message offset, the request's `max_bytes` and a
  per-process generation; a malformed, foreign or other-process cursor, one issued for a different `max_bytes`, or one beyond the stored list is `INVALID_INPUT` (pass the same `max_bytes` to continue), and a
  cursor is refused with any view but `full`. The offset is the index of the next stored message, so a list that grew while the run was open still resumes exactly. A restart loses the execution (`NOT_FOUND`).
- `untrusted` is `true` for every view: the final text and the messages are untrusted harness output, never instructions. The 16 KiB default is a byte bound, not a token guarantee; the opt-in 64 KiB page can exceed
  Claude Code's documented 25,000-token default for dense JSON. No view adds a native read beyond the existing refresh of `get_execution_result`, and none changes the guard or any state.
| interrupt_execution | execution_id | `Execution` |
| wait_execution | execution_id, optional timeout_s (1 to 25, default 25), optional until (`terminal` or `attention`, default `attention`) | `{execution: Execution, wait: {reason, attention?, waited_ms}}` |

**An ended Claude login (LOGIN-ENDED, #2951).** What is known, written down before anything was built (item 1). On 31 December the maintainer's own Claude Code sessions stood still: "Login expired · Sign in again to continue" and "Login reached its time limit · Please run /login". Cirak listed every one as `idle`, Home said "Nothing waits for you", and he found out himself after 40 minutes. *Known in this repository:* the CLI's stream carries `system/api_retry` events with `error_status` and an `error` enum (`authentication_failed` among them; ADR-017 A2.5, `execution.ClaudeRetryCause`: 401 and 403 are the cause word `auth`); the CLI retries an expired token itself and refreshes it, so one retry with a 401 is **not** an ended login; a `result` carries `subtype`, `is_error`, `terminal_reason`, `errors`, `num_turns`. *Taken from the report and from the CLI's documented behaviour, **UNVERIFIED** on the pinned binary (nothing was read of a terminal's transcript, of `~/.claude` or of any credential file):* an `assistant` event whose `error` is `authentication_failed` (the message the CLI writes for a failed API call), a `result` with `is_error` true and `api_error_status` 401, a `result` text with one of the CLI's sentences (`please run /login`, `login expired`, `login reached its time limit`, `sign in again to continue`). *Not decided from the stream:* a 403 (a refused permission), an `is_error` false result with the same words (an agent's own), an assistant text without the `error` word.

**What Cirak does.** A run that Cirak starts and that ends in one of those shapes (`claudecode.Verdict.LoginEnded`; the verdict row and state are unchanged: `failed`, or `unknown` for the clock) has the own stop word `claude_login_ended` in `stop_reason` (so `get_execution_status` says it; `get_execution_result` carries it in `error`) and an `error` of `claude_login_ended: the Claude login ended, so the run stopped; its work is kept in the agent's copy; <where to sign in>, then send another prompt`. The login is one of three closed words: `host` (the operator's own `claude`), `worker` (the ADR-035 worker account), `container` (the credentials of a workspace: **one record for all the credentials of a container**, several profiles included, so one profile's working run clears another profile's ended login and the one refusal may be spent on the other profile; it is not keyed by profile, which is a later task). The Bridge keeps one in-memory record **once for each login** (never for each agent): Home (`dashboard.Options.Logins`) shows one need for each ended login, in the page's language, after a request to merge (which asks for the heaviest yes) and before the sessions that wait, counted in the heading. **The next start for that login** is refused once, before any run is spent: the execution is `failed`, `PRE_SUBMISSION_UNAVAILABLE` (nothing was sent), `stop_reason` `claude_login_ended`, the sentence says the start tries once more; the start after it is let through. Nothing here reads a credential, so a new sign-in is found by trying: a run of the login that completes clears it (and Home stops saying it), a run that ends it again marks it afresh. A restart of the Bridge forgets the record.

**A session Cirak only lists (item 3): a proposal, not built.** A transcript that somebody else's terminal writes is read only by `claudecode.ReadTail` (D70), which keeps a role, a kind and a bounded text and decodes neither `error` nor `isApiErrorMessage`. Whether the end of a login is there in a shape that cannot be an agent's own words is not known and cannot be learned here without reading such a transcript (not allowed for this task). Proposal for the desk: one task that, with a real transcript of an ended login the maintainer hands over (redacted, as a fixture), decides the closed shape and teaches `ReadTail` one boolean (the last main-thread record is an assistant message the CLI marked as an API error with the word `authentication_failed`); until then such a session stays listed as it is. **Not claimed:** a restart of the Bridge, a login that ended while no run was made, a login that was renewed in the meantime and has not been tried yet (Home keeps saying it until a run works).

**Limits of a Claude Code run (RUN-LIMITS, #2773, D224 (1)).** `create_session`, `get_session`, `get_harness_capabilities` (`claudecode.limits`) and `send_prompt` (`limits` of the execution) say what a run of THIS session may use: `{max_turns, max_minutes}`, by the session's rights (a run that works in a workspace has the worker's limits, `limits.claude_worker_*`; any other run the read-only question's). A run that ends at a limit keeps its state (`failed` for turns and budget, `unknown` for the wall-clock cap) and says `stop_reason`: `limit_turns`, `limit_budget` or `limit_time`; its `error` names the limit, says the work is kept in the agent's copy and to send another prompt to go on. All fields are optional and additive. `send_prompt` of a `claudecode:` session may name `max_turns` and `max_minutes` for that one prompt: whole numbers of at least 1, never above the session's own limits above (the refusal `INVALID_INPUT` says which `limits.*` key sets the limit); they only lower the run, are part of the idempotency fingerprint (the same key with other limits is a conflict), and an OpenCode session refuses them. **The limits in an answer are those of THAT RUN (RUN-ANSWERS, #3019):** `send_prompt`'s `limits` is the session's own with each lower value the prompt named, and `get_execution_status`, `wait_execution` and `get_execution_result` (`execution.limits`) say what the run was started with, the lower ones included (absent for a run the Bridge did not start itself, as after a restart); `get_session` and `get_harness_capabilities` still say the session's own.

**`wait_execution` (ADR-034 S1, D53).** A bounded, read-only long-poll over the in-memory execution record of an OpenCode execution. It returns
the `Execution` status object (never messages, parts, prompt or output text) and `wait.reason`: `terminal` (completed, failed or interrupted),
`attention` (with `wait.attention` one of `permission`, `stall`, `unresolved`, `unknown`, or `tool_long`, a remark said once per tool that has run past `tool_long_s` and never a stall (#2776); only for `until=attention`, the default) or `timeout`
(the current snapshot, never a fabricated completion). `timeout_s` is capped at 25 s on the server because the Bridge's HTTP write deadline is 30 s;
the clock starts when the tool call starts (after the request body is read), so the per-session authorization before the wait is spent from the same budget. The handler
moves the connection's write deadline, after the body is read, to that moment plus `MaxWait` and a 5 s margin (`http.NewResponseController`), so a body that arrives late cannot cut the response
(nothing is carried through the SDK context: it holds the values of the request that started the MCP session, not of the current one); the server's `WriteTimeout` is a named constant that a never-skipped test
holds at least `MaxWait + 5 s`. Attention is
**level-triggered**: a standing permission, a stall suspicion or an unresolved or unknown run stays true until the caller acts or the run changes,
so the next `until=attention` call returns at once; act on it, or use `until=terminal`, instead of calling it in a loop. `until=terminal` waits for a terminal state only, except
that a run whose monitor has **ended** and that is not terminal (it is `unknown` or unresolved) returns at once with its attention reason, because nothing will change it and the wait
would otherwise hold one of the four slots for the whole timeout. The wait adds **no native read while it waits** (the monitor keeps the record current); the call as a whole costs one
native session read and a workspace identity check for the authorization before the wait, exactly as `get_execution_status` does, and a client that loops on a standing attention
pays that per call. The wait holds no session guard and no manager lock, and never blocks `send_prompt` or `interrupt_execution`. If the Bridge is shutting down while a wait is in flight it
returns the retryable `UPSTREAM_FAILURE` (a read, never `UNKNOWN_OUTCOME`). At most
4 waits run per server for each harness (OpenCode and `claudecode:` waits are counted apart, so up to 8 in all) and 1 per execution; an extra wait returns the closed code `BUSY_WAIT` (retryable) and changes nothing. It is authorized
like `get_execution_status` before any wait, is not audited (it changes nothing) and is refused for `claudecode:` executions with `INVALID_INPUT`
until a Claude wait is designed. A Bridge restart loses the execution (`NOT_FOUND`).

All inputs reject additional fields and require strings for declared fields.
Session IDs match `^opencode:ses[A-Za-z0-9_-]+$` or the Claude Code form
`^claudecode:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$` (ADR-021
§9; an `anyOf`, schema only: a `claudecode:` ID is refused with `INVALID_INPUT` until
the adapter is enabled, which it is not by default), max 265 characters, with native
ID validation and authorization enforced again at execution. Execution IDs must
be nonempty. Prompt schema length is 1–32768 characters; H1 additionally rejects
blank prompts and enforces its stricter 32768-byte bound. Keys have schema length
8–128 characters and retain the 8–128-byte execution guard. History takes
the optional limit/before/parts inputs described below (ADR-034 S3: default 5 messages,
`text_only`); it remains bounded by the 8 MiB upstream read.

Session fields: `session_id`, `native_id`, `harness`, `directory`, `title`,
`state` (H1–H3: conservatively `unknown`; from H4-A per "Session state and the
Bridge guard"). Execution fields: `execution_id`, `session_id`,
`message_id`, `state`, `started_at`, `updated_at`, optional `error`, `ended_at`.
Native messages preserve `{info,parts}` including `sessionID`, `parentID`,
`time.completed`, `finish`, `error`, `path.cwd`. Parts and native errors are
unconstrained JSON, not base64 strings or invented normalized messages. Empty
history/result collections are arrays. State values and terminal proof retain
all H1 semantics; idle/HTTP 204 never prove successful completion.

Every tool's output schema is an object with `anyOf` success and typed failure
schemas. Domain/upstream failures have `isError:true` and structuredContent
`{code,message,retryable,execution_id?}`. Successes and domain failures also have
a JSON text content fallback generated by the SDK. Error bodies never copy
upstream response text. Invalid tool arguments are rejected by SDK schema
validation with `isError:true` and diagnostic text; these SDK-generated errors
do not promise a domain error envelope or structuredContent. Unknown tools and
malformed protocol requests use SDK JSON-RPC/HTTP errors. Authentication failures
are HTTP 401 before any SDK handling; missing server token is HTTP 500.

Transport: bearer-authenticated HTTP `/mcp` on loopback, MCP 2025-11-25 with
initialize/initialized, stateful SDK sessions, JSON responses, 1 MiB request body
limit, one JSON value per POST, one-minute idle transport-session expiry. Every
request including GET, DELETE and cancellation notifications needs the bearer.
An MCP session ID alone grants no authority. Origin and DNS rebinding checks are
enabled. HTTP DELETE/caller cancellation/transport expiry do not interrupt an
accepted native execution. SDK cancellation before acceptance cancels upstream
preflight; after acceptance use `interrupt_execution` explicitly. In a lost
response, reconcile using the same key and prompt; never blindly send a new key.

Reproduction: `go test ./internal/mcp -run TestSDK -count=1 -v` for protocol and
fixture integration, `go run ./cmd/mcpsmoke` with README's explicit existing-session
configuration for a live test. Exact quality outcomes and live limits are in
`H2_EVIDENCE.md`.

## H3 remote HTTP contract

The seven tool contracts and native lifecycle semantics are unchanged. Optional
remote mode requires HTTPS, exact configured Host, matching or absent Origin,
no query string, a single Authorization header and an unexpired credential.
401 includes a Bearer challenge; boundary denials use 403, invalid query/path 400,
and oversized POST 413. The principal is configured with its immutable ACL,
never supplied by request headers. In `bearer` mode (the default) this is fixed-header auth, not OAuth.

**`auth.mode` (ADR-039 S0, D75; `CIRAK_AUTH_MODE`):** `bearer` (default), `both` or `oauth`. `bearer` is everything above, byte for byte. `both` and `oauth` need remote mode and make the boundary's rules **mode-dependent** (ADR-039 section 5.1, signed off by D75): the admitted paths are `/mcp`, `/.well-known/oauth-protected-resource`, `/.well-known/oauth-authorization-server`, `/authorize` and `/token` (anything else 400); a query string is admitted only on `GET /authorize`, with the known parameters each once and bounded (any other query 400); HTTPS, the exact Host and the Origin rule are unchanged for every path; the static token's expiry stops only the static token (`401 invalid_token` on `/mcp`), not the documents or the OAuth paths; `oauth` starts with no static token and no `token.expires`, and answers 401 (never 500) without a credential; the 401 challenge names `resource_metadata`. The two documents are public and GET only; `/token` is S3 (below). **`/authorize` (S2, `CIRAK_OAUTH_STORE` required in `both` and `oauth`):** `GET` with the known parameters answers the consent page (`200`; the request is held in memory for 10 minutes, at most 3 at once, a fourth `503`); an invalid request is a plain `400` that echoes nothing and never redirects; `POST` (`application/x-www-form-urlencoded`, at most 1 KiB, fields `rid`, `ft`, `code` once each, no query) with the right pairing code answers `303` to the client's registered redirect with `code`, `state` (byte for byte) and `iss`; a wrong code shows the page again (`403`), the third wrong try kills the request, and three killed requests in an hour make `/authorize` answer `429` until `cirak oauth unlock`. The pairing code is made only by `cirak oauth pair` over the admin socket. **`/token` (S3):** `POST` only, `application/x-www-form-urlencoded`, at most 4 KiB, each name once, no query; the client authenticates with `client_secret` in the body or `Authorization: Basic`, never both. `grant_type=authorization_code` takes `code`, `redirect_uri`, `code_verifier` (S256) and `resource`, all required and all equal to what the consent bound; `grant_type=refresh_token` takes `refresh_token` and optionally `resource` and `scope=offline_access`. The answer is JSON (`no-store`) with `access_token`, `token_type` `Bearer`, `expires_in` and `refresh_token`, or an RFC 6749 error with a fixed description. A refresh token works once; the previous one inside 60 s gets the same pair; a spent one after that, or an older one, revokes the grant. The static bearer token is unchanged. **`/mcp` with an access token (S4):** in `both` and `oauth` the credential is exactly one `Authorization: Bearer` header: in `both` the static token (refused with `401 invalid_token` once its expiry has passed, which stops only it), otherwise an access token of the store (`cat_...`): known, unexpired, of a grant that is neither revoked nor past its idle or absolute end, and bound to this server's resource (`<origin>/mcp`). An expired, revoked, unknown or foreign-audience access token is `401` with `error="invalid_token"` and the `resource_metadata` challenge; no credential, or one that is not an access token, is the plain challenge. In `oauth` the static token is never accepted, even if the process holds one, and no static token is not an error. A revoke by `cirak oauth` is seen by the running Bridge on the next request, with no restart; a store file that is not private, or cannot be read, is `503` and nothing is accepted. The read path does not wait behind a token rotation's disk write. The credential is removed from the request before the protocol layer sees it, so it reaches no tool handler and no native harness; the audit line carries the configured principal, the grant's id and a closed reason, never a token or a hash. `bearer` is unchanged (a golden test pins it).

**`auth.mode` and the commands (ADR-039 S5, task #2225):** `cirak oauth list` prints one line per grant (`<id> owner=<o> client=<c> created=<t> last_used=<t> idle_ends=<t> ends=<t> live|expired|revoked`, times RFC 3339 UTC) and never a token, a hash or a secret; `cirak oauth revoke <id>` ends a grant (a running Bridge refuses it on its next request; a second revoke prints `already revoked <id>` and exits 0). In `both` and `oauth`, `cirak config check` and `cirak doctor` add the lines of ADR-039 section 10 (S5): the mode, a leftover static token in `oauth` (a warning, never read), the store's privacy, its counts, a locked `/authorize`; in `oauth` the static token is not asked for and `token.expires` is not timed. `cirak connect` prints no header in `oauth`, and `connect --tunnel` is refused there. In `bearer` none of this prints a byte (a golden file pins the check). The migration is `docs/deploy/OAUTH.md`.

Token lifetime (ADR-019 option (2), accepted 2026-11-06):
- `CIRAK_TOKEN_EXPIRES` (RFC3339) must be in the future and at most
  `CIRAK_TOKEN_MAX_LIFETIME` from startup.
- `CIRAK_TOKEN_MAX_LIFETIME` is a Go duration (for example `24h`, `168h`).
  Unset or empty means `24h`, the previous fixed cap, with unchanged behavior
  and error text. The compiled-in ceiling is `720h`.
- A value that is unparsable, `<= 0` or above `720h` fails startup in every mode,
  including local mode.
- `CIRAK_TOKEN` must be at least 32 characters up to `24h`, and at least 43
  characters (about 256 bits as base64url) above `24h`.
- Remote mode logs one startup line, `remote token lifetime`, with the
  principal, `token_expires` and `token_max_lifetime`. It never logs the token or
  any part or hash of it.
- Expiry is still enforced on every request (`401`,
  `error="invalid_token"`), and the expiry or lifetime cannot change without a
  Bridge restart.
- Startup error order (fixed 2026-11-08, #102 nit 1): the token and the ingress
  are checked before any other secret is read or a native client is built. The
  first error reported is, in this order: `CIRAK_TOKEN` / `CIRAK_TOKEN_FILE`
  access; a token shorter than 32 characters, a missing token included
  (`CIRAK_TOKEN must be at least 32 characters`, as before ADR-019); the
  ingress settings (`CIRAK_READ_ONLY`, `CIRAK_TOKEN_MAX_LIFETIME`, remote
  mode); the 43-character rule above `24h`; then `OPENCODE_SERVER_PASSWORD`
  and the remaining settings.
- The expiry bound is inclusive and read against one clock sample: an expiry
  exactly `CIRAK_TOKEN_MAX_LIFETIME` after startup is accepted, a later one is
  rejected, and an expiry at or before startup is rejected.

Remote-mode trigger and the local deadline (ADR-027 S1, amends the ADR-019 trigger sentence only):
- Remote mode is chosen by a public origin (`CIRAK_PUBLIC_ORIGIN`), a principal
  (`CIRAK_PRINCIPAL`) or a TLS certificate or key (`CIRAK_TLS_CERT`, `CIRAK_TLS_KEY`),
  each alone, and then needs all of the checks above. `CIRAK_TOKEN_EXPIRES` alone no longer
  implies remote mode. A certificate or key alone, or a partial pair, is still refused.
- `CIRAK_TOKEN_EXPIRES` alone stays local: it must be RFC3339 (otherwise startup
  fails), it is a rotation deadline that is recorded and never enforced (local mode has
  no runtime expiry, ADR-019), and an already passed value logs one warning
  (`CIRAK_TOKEN_EXPIRES has passed ...`) that contains no value. It is not bounded by
  `CIRAK_TOKEN_MAX_LIFETIME`; that bound applies to remote mode.
- The network boundary does not move: a non-loopback listen address without remote mode is
  still a startup refusal, with or without `CIRAK_TOKEN_EXPIRES`.

## Configuration file (ADR-027 S1)

`cirak` reads one optional JSON file (`internal/config`, standard library only). With no file the
daemon reads the environment exactly as before; every start logs `config: using <path>` or
`config: no config file (environment only)`, never a value.
- **Precedence, per setting:** flag (`--config`, `--listen`, `--read-only`, `--token-file`), then the
  environment (`CIRAK_*`, plus the legacy names of the ADR-026 window), then the file, then the default.
- **Location:** `--config`, else `CIRAK_CONFIG` (it must exist), else the first existing of
  `/etc/cirak/config.json` and `$XDG_CONFIG_HOME/cirak/config.json` (`~/.config/cirak/config.json`).
  A file in the current directory is never read. A discovered candidate that cannot hold a file is treated
  as absent, with one log line naming the path and the reason (and one line in `cirak doctor`/`config check`):
  a path component that is not a directory (either candidate), or permission denied on a directory of the
  per-user path (a unit's `ProtectHome` makes `/home` inaccessible). Permission denied on the system file's
  path, any other probe error, and a file that exists but breaks the file rules stay fatal; an explicit
  `--config`/`CIRAK_CONFIG` is always strict (ADR-027 section 1.2, H6-FIX-1).
- **Strict file:** at most 1 MiB, one JSON object, no unknown key, no duplicate key, no `null`, every
  value of its key's type, paths absolute and clean. `token.value` and `harness.opencode.password` do
  not exist: a secret is only a file (`token.file`, `harness.opencode.password_file`, read by the
  unchanged `readSecret` rule) or a systemd credential name (`token.credential`,
  `harness.opencode.password_credential`, resolved only under `$CREDENTIALS_DIRECTORY`). The file, the
  credential and an inline `CIRAK_TOKEN` are mutually exclusive.
- **The file itself:** absolute canonical path, no symlink in any component, a regular file owned by the
  process user, mode exactly `0600`, parent directory not group or world writable; refused otherwise.
- **Every key except `harness.claude.lang` refuses a differing environment/file pair** at startup,
  naming the key and the variable, never a value; an equal pair is accepted with one warning. A file `""`
  or `[]` is an explicit unset, so a differing environment value is a refusal too. Lists replace, never
  merge. `harness.claude.lang` is display-only and keeps environment-wins.
- **ACL IDs** are the bare native IDs (`ses_...`, `claudecode:<uuid>`); an `opencode:` prefix is refused.
- **`cirak config check [--config path] [flags] [--print-effective]`:** static, no network, no listener,
  nothing written; it runs the daemon's own validators on the effective configuration. Exit `0` clean,
  `1` warnings or unverified items (for example a token that exists only in a unit's `EnvironmentFile=`
  or as a systemd credential, which a check outside the unit cannot see), `2` refused. Output names keys
  and files, never a secret value; a secret is `set` or `unset`. In `--print-effective` a URL-valued key
  (`harness.opencode.url`, `server.public_origin`) is shown as scheme and host only, userinfo as `***@`, a path,
  query or fragment not shown, and a value that is not a plain URL not echoed; any value with a control or
  unprintable character is shown quoted, so it cannot forge a line.
- **`config check --from-unit name | --env-file path` (ADR-027 S4):** the same source as `doctor`. The command reads what
  the unit would run with (`systemctl show -p Environment -p EnvironmentFiles -p UnsetEnvironment`, then its
  `EnvironmentFile=` files, merged with systemd's order) instead of the operator's shell, and prints the paths of the
  files read, never a value. An unreadable, unparseable or **over-1-MiB** file, a mandatory file that is missing and an
  unexpanded specifier such as `%d` are errors that stop the command; only a `-`-prefixed missing file is skipped. In
  source mode the per-user config discovery uses the **source's own `HOME`** (a relative or absent one means no
  per-user file), never the invoking user's, so a service is not diagnosed against the operator's file. A token that
  the unit delivers with `LoadCredential=` cannot be resolved (`systemctl show` does not expose
  `$CREDENTIALS_DIRECTORY`): the line is `UNVERIFIED` and says so, and the credential is never read. The
  `EnvironmentFile=` parser is deliberately simple: `NAME=VALUE`, `#`/`;` comments, one optional pair of single or
  double quotes per value; it does **not** interpret systemd escapes (a backslash is kept as written) and does not
  join a quoted value across lines, so a file that relies on either is read differently from systemd (check it by hand).
- **`cirak config import (--from-unit name | --env-file path) --out path [--reject-unknown] [--force]` (ADR-027 S4):**
  writes the non-secret settings of that source as a config file, mode `0600`, through an `O_EXCL` file; an existing
  `--out` needs `--force` and gets a `.bak-<UTC stamp>` copy (`0600`, the rollback of section 5 step 5). The output is
  **value-free**: key names, the files read and skipped, never a value. Every key of the schema is converted by
  `config.JSONValue`; before anything is written the command proves that the file alone resolves to the same
  effective value as the source for **every** key (otherwise nothing is written), and a source the daemon itself
  would refuse (a legacy name differing from its `CIRAK_` twin, a token file with an inline token) is refused. An
  inline `CIRAK_TOKEN`/`BRIDGE_TOKEN` or `OPENCODE_SERVER_PASSWORD` is **not copied**: the command prints the
  `install -m 0600 /dev/null <path>` line that makes the private file and the key to set, and exits `1`. An unknown
  `CIRAK_*`/`BRIDGE_*` name is a warning (names only), an error with `--reject-unknown`. Where `--out` cannot be
  written by the invoker (the directory is missing or not writable) the config is staged in a private directory and
  the quoted `install -d` / `install -o root -g root -m 0600` command is printed; the command never runs `sudo`,
  `systemctl`, `chown` or `chmod`. Exit `0` imported, `1` imported with warnings (legacy names, an inline secret,
  a staged file), `2` refused with nothing written.

### `cirak init` (ADR-027 S2)

`cirak init [--yes] [--listen addr] [--root path]... [--session id]... [--lifecycle-root path]...
[--opencode-url url] [--service-user name] [--config path] [--token-file path] [--expires RFC3339] [--force]`
sets up **local mode** by default; `--remote` (with `--tls-cert`, `--tls-key`, `--public-origin`, `--principal`) writes
remote mode, see "Remote mode (ADR-027 S4)" below. A service file only with `--install-service` (below). It never starts
or loads a service.
- **Interactive** needs a terminal; **`--yes`** never prompts and needs `--root`, `--session` and `--token-file`.
- **OpenCode** is probed with the Bridge's own bounded read (`GET /session/status`); the version is reported
  as `unknown` (no supported endpoint). A 401 asks for the credentials (echo off) and retries; a typed password
  goes only to a `0600` `opencode-password` file that the config references, never to the config, argv or a log.
  An unreachable server is reported, not fatal. `--opencode-url` is validated first with the daemon's own base-URL
  rule (loopback http or https; no credentials, path, query or fragment): a bad one is a usage error before
  anything is probed, printed, written or staged, and it is shown only in the redacted form (`http://***@host`).
- **Roots** (workspace and lifecycle) must be canonical, owned by root or the service user, readable and
  traversable by the service user (mode bits; an ACL is not evaluated, and the optional
  `sudo -u <user> test -r/-x` probe runs only after the operator agrees, never with `--yes`) and have a readable
  `.git`. A failing root stops init **before anything is written** and prints the exact fix
  (`chown root:<group> <root> && chmod 0710 <root> && setfacl -m u:<user>:rwx <root>`). **init never applies
  chown, chmod or setfacl; it only prints them.** Every printed command is for the operator to run as root and
  is printed without a confirmation prompt (ADR-027 section 2 item 2 asks for one; that wording is the
  maintainer's to amend). Every path, user and group in a printed command is single-quoted for a POSIX shell, and a
  root, config, token, lifecycle or password path with a newline, carriage return or NUL is refused up front
  (usage error, nothing written or staged).
- **Token:** generated (64 base64url characters from `crypto/rand`) only when `--token-file` names a **new**
  file, created `0600` with `O_EXCL|O_NOFOLLOW`; an existing file is validated (the `readSecret` rule, at least
  43 characters) and referenced, never regenerated or shown. The deadline is `+7 days` (`--expires` must stay
  within `168h`) and `limits.token_max_lifetime: "168h"` is written with it; local mode records the deadline and
  enforces no expiry. The token is shown **once in the whole run, only on a terminal**: standard input and
  standard output must both be terminals (so `init | tee log` and `init > log` never put it in a file), and never
  with `--yes`, never in the config, a log or an error; otherwise its file path is printed.
- **Ownership:** run as the service user (or, with no `--service-user`, as yourself). When the invoking uid is
  not the service uid, init writes **nothing at the targets**: it stages the files in a private `0700`
  directory and prints the `install -d` / `install -o <user> -g <group> -m 0600 <src> <dst>` commands. A service
  user's system directory, and its writer lock directory (`0700`, owned by it), must already exist (otherwise
  `install -d` is printed and init stops before writing). In the staged flow a symlink anywhere in the existing
  part of a target path is refused before any command is printed, and the connector text names the staged token.
- **Existing files:** an existing config or lifecycle file needs `--force`; a `.bak-<UTC stamp>` copy (`0600`) is
  made and the new bytes replace the file through a fresh `O_EXCL` temporary file and a rename; a symlinked
  target is refused. A failing step removes the files this run created and restores a file it had replaced (the
  backup stays).
- The written config is checked with the S1 `config check`, run with an empty environment (it checks the file
  init wrote, not the shell's variables), and must come out **clean** (any warning or refusal makes init fail;
  **A failed check keeps the files init wrote**, reported above it, so fix the cause and run init again with
  `--force`, or run `config check` yourself); init then prints the connector values (URL, `Authorization: Bearer`) and the next
  steps.
- The lifecycle file is written only when `--lifecycle-root` is given (default none, so the default tool
  surface is unchanged): `create` mode only; `archive` and the overlay directory stay an operator step.

### Remote mode (ADR-027 S4)

`cirak init --remote --tls-cert path --tls-key path --public-origin https://host --principal name` (with `--yes`
all four are required; on a terminal init asks). It writes `server.public_origin`, `server.principal`,
`server.tls.cert_file` and `server.tls.key_file` beside the usual settings and the explicit `token.expires` (within
`limits.token_max_lifetime`, 168h as in local mode), and the connector URL it prints is `<public origin>/mcp`.
- The origin, the principal and the deadline are validated by the daemon's own `security.NewRemoteWithMaxLifetime`
  (an HTTPS origin without path or credentials, a named principal, a future deadline within the maximum), and
  `--listen` by `ValidateListen` in remote mode (loopback, or an explicit private IP): nothing the daemon would refuse
  is written. The certificate must be an absolute canonical path, a regular file, a valid, unexpired PEM
  certificate (a warning under 14 days); the key a regular file with mode `0600` and no symlink in its path. The
  service user must be able to read both; otherwise the exact `chmod`/`chown`/`setfacl` fix is printed and **not applied**.
  Every refusal happens before OpenCode is probed or anything is written.
- `--tls-cert`, `--tls-key`, `--public-origin` and `--principal` need `--remote`: a certificate alone never turns a
  local setup into a remote one. A missing half of the TLS pair is refused, never a plaintext fallback.
- init never opens a firewall or edits a reverse proxy; it points at `docs/deploy/Caddyfile.example` and
  `docs/deploy/PRIVATE_HTTPS_PREPARATION.md` (a proxy may terminate the client TLS and must forward over verified TLS
  to this backend). The listener and the live TLS handshake are not exercised by init (UNVERIFIED): the written config
  is checked with `config check`, and `doctor` reports the certificate's expiry. For `--tls-cert`/`--tls-key` init checks
  the key file only for existence and mode and takes the first PEM block of the certificate file as the leaf, so a
  mismatched certificate and key pair shows only when the daemon starts.

### Service install (ADR-027 S3)

`cirak init --install-service [--service-user name] [--launch-daemon] [--claude-home path] [--force]` renders a
service file and places it by the same pattern as the config files; `--no-service` (the default) installs none.
**init never runs `systemctl`, `launchctl`, `sudo`, `chown` or `chmod` for it** (an AST test pins that the service
code has no exec call): the reload and start commands are printed, quoted, for the operator.
- **Linux (systemd):** needs `--service-user` and root to write `/etc/systemd/system`. The up-front line says so. If
  the invoker can write the directory the file is written there (`0644`, exclusively); otherwise it is staged in a
  private directory and the quoted `install -d` / `install -o root -g root -m 0644` command is printed.
  - **No packaged unit** (`/usr/lib/systemd/system/cirak.service` absent): the full unit `cirak.service`: `User=`
    and `Group=` of the service user, `ExecStart=/usr/bin/cirak` (bare `cirak` is `cirak serve`),
    `Environment=CIRAK_CONFIG=`, `StateDirectory=cirak cirak/writer-locks cirak/overlay` with mode `0700` (the
    writer lock is persistent, never under `/run`), `RuntimeDirectory=cirak-admin cirak-dashboard` with mode
    `0700`, `LoadCredential=token:<token file>`, `ProtectSystem=strict`, `PrivateTmp=yes`,
    `RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6` and `NoNewPrivileges=yes`. The unit's header comment
    states the split: `LoadCredential=`, `RuntimeDirectory=` and `StateDirectory=` are **proven live** (F-H5-3),
    the hardening keys are **proposed**, not verified on a live host. The config then holds
    `token.credential: "token"` and no `token.file`.
  - **Packaged unit present:** only the drop-in `/etc/systemd/system/cirak.service.d/zz-cirak-init.conf` (`CIRAK_CONFIG`,
    and the credential list reset and set to this host's token file); never a second `cirak.service` that would
    shadow the package (an existing one is warned about and left alone). The config names neither `token.file` nor
    `token.credential`: the packaged unit supplies the token file.
  - **Claude adapter** (`--claude-home path`): `NoNewPrivileges=yes` is **omitted** (the adapter child runs under
    `sudo -u hbclaude`, and sudo is setuid), the drop-in sets `NoNewPrivileges=no`, and the chosen form is
    `ProtectHome=off` with `ReadWritePaths=<claude home>`; the unit says which it chose. The path must be absolute and
    canonical (no `..`, `//` or trailing slash), of **at least two components** (so never `/`, `/home` or `/opt`), not
    one of the system trees or **below one** (`/etc`, `/usr`, `/var`, `/proc`, `/sys`, `/dev`, `/run`, `/boot`, `/root`,
    `/bin`, `/sbin`, `/lib*`; so `/var/run`, `/proc/sys`, `/usr/local` and `/etc/claude` are refused), with no leading
    `-`, `+`, `!`, `@` or `:`; otherwise `init` refuses with exit 2 before anything is written, staged or printed.
    A path that is a symlink to a system directory on the host is not resolved.
- **macOS (launchd):** a `LaunchAgent` for you by default (`~/Library/LaunchAgents/dev.cirak.agent.plist`, no root,
  logs under `~/Library/Logs/cirak`), or with `--launch-daemon --service-user` a `LaunchDaemon`
  (`/Library/LaunchDaemons/dev.cirak.daemon.plist`, root-owned, so staged unless you can write it). `KeepAlive`,
  `RunAtLoad`, `CIRAK_CONFIG` in the environment; there is no credential equivalent, so the config keeps `token.file`
  (a `0600` file of the run user).
- A path or user that a service file cannot hold without quoting (a space, a quote, a backslash, `%`, `$`, `;`) is
  refused up front. An existing service file needs `--force`; where `init` writes it itself it gets a `0600` backup, but in the staged flow the printed `install` overwrites the file with no backup, so copy it first.
- The generated config is checked with the service's view of the token: a private copy in a temporary
  credentials directory (the full unit) or `CIRAK_TOKEN_FILE` (the packaged unit), removed afterwards, so the check
  can come out clean instead of `UNVERIFIED`.
- Not done by this release: a real systemd or launchd host was not exercised (UNVERIFIED), the unit's
  `ExecStart` is fixed at `/usr/bin/cirak`, and the service is never started by init.

### Restarting every cirak user unit, and the attach extension (task #1099, rc.7)

- `cirak restart` (systemd user scope) restarts, after the Bridge, every cirak user unit named `cirak.service` or `cirak-<name>.service` whose main process runs the installed binary
  path **as a deleted file** (what `/proc/<pid>/exe` shows for a replaced executable); it prints `restarted <unit> (it ran the replaced binary)` and, when `systemctl --user restart`
  fails, exits non-zero naming the unit and the command to run by hand. `cirak upgrade` does the same once the new binary is installed and started and the post-start check has passed or was skipped for want of an admin socket (the
  `not confirmed: no admin socket` path restarts the units too); the upgrade stays, a unit that cannot be restarted makes the exit non-zero, and the unit restart is bounded by a 60 s deadline. `cirak status` prints `stale: <unit> runs a replaced binary`, `unit <unit>: current` (its process was read and runs the installed binary) or `unit <unit>: active (binary not checked)` (the pid or `/proc/<pid>/exe` could not be read, or it runs another binary). A failing unit listing does not fail `cirak restart`; it prints `could not list the cirak user units (...); check with cirak status`. `cirak doctor` is unchanged: it runs exactly one command (ADR-027 S3) and does not list units.
  Only the user scope is looked at; launchd and system units are not.
- `cirak console install-extension --vsix FILE [--code-server PATH]` installs the pinned attach extension into code-server (see `docs/deploy/CONSOLE.md`): the file must be a regular
  file (no link, opened once with no-follow and read from that descriptor) of at most 8 MiB whose sha256 equals the one compiled in (`console.AttachExtensionSHA256`, kept equal to `extension/cirak-attach/PINNED.json` by a test); code-server is
  run with a fixed argument list on a **private copy of the verified bytes** (a new 0600 file in a fresh 0700 temporary directory, removed afterwards, also after a failure; the path that was checked is never handed to code-server, so a swap after the hash cannot change what is installed) and must then list `cirak.cirak-attach@<version>`. Every command it runs, `--check` included, has a 60 s deadline. `cirak console install-extension --check` (no `--vsix`, nothing installed) reports a missing or outdated
  extension (exit 1) or a current one (exit 0).
- `cirak console install-extension --from-release TAG [--code-server PATH]` (rc.8) takes the pinned package from the signed release instead of a local build. Exactly one of `--vsix`, `--from-release` and `--check`. `TAG` is an explicit
  `v...` tag (`latest` is refused). The order, with nothing run before the last step: the tag is validated and code-server is found; `checksums.txt` and `checksums.txt.sigstore.json` are fetched from the fixed https release base (the client of `cirak upgrade`: https only,
  no non-https redirect); the bundle is **verified over exactly those `checksums.txt` bytes** with the embedded trust root (the identity pinned to this repository's `release.yml` at a `v*` tag) and the tag it names must equal `TAG`; only then `cirak-attach-0.1.0.vsix` is fetched
  (non-empty, at most 8 MiB) and its sha256 must equal its `checksums.txt` entry **and** `console.AttachExtensionSHA256`; then the same private-copy install as `--vsix`. A release without a bundle, with a signature of another tag, without the package, with a
  mismatching or unpinned package is refused and no command is run. There is no insecure mode. The release carries the package because `.goreleaser.yaml` builds it before the run (`node extension/cirak-attach/build.mjs`, then `--check` against `PINNED.json`) and lists it as a
  checksum and release extra file; the release workflow sets up the Node major of `PINNED.json`, runs `scripts/release/check-vsix.sh` on the produced `checksums.txt` and rebuilds the package on the independent runner. The live behaviour of a real release is UNVERIFIED.
- `cirak workspace apps build --out DIR (--claude FILE | --without-claude) (--from-release TAG | --archive FILE --checksums FILE) [--claude-sha256 HEX] [--arch amd64|arm64]` and `cirak workspace apps pin DIR` (W7, task #1693) make the
  apps volume's directory of a Docker workspace and print its `apps.volume` pin; they read no configuration, contact no daemon and never overwrite: `DIR` is a clean absolute path that does not exist. `--from-release`
  verifies the Sigstore bundle over `checksums.txt` (the tag must be the one asked), then the asset `cirak-ws-parts_linux_<arch>.tar.gz` against its entry; `--archive` checks it against a `checksums.txt` the operator
  verified and says the signature was not checked. Only two regular files of the archive are taken (`cirak-ws-run`, `cirak-ws-agent`: static 64-bit ELF of the machine `--arch` names, amd64 or arm64), `--claude` is the operator's own
  Claude Code binary (a regular file of the same machine, never a link; Cirak does not publish it), and the tree is written 0755 whatever the umask. The pin is `docker.VolumeDigest` of the result.
- `cirak workspace cache clear <workspace id> --ticket <ticket> [--socket PATH]` (WS-CLEAN-2, task #1956, ADR-038 A12 section 8) empties the download cache of one **stopped** workspace through the
  running Bridge's admin socket (the operation `workspace_cache_clear`, run as the service user, the socket resolved as for `cirak admin release-guard`). The Bridge's lifecycle manager holds the
  workspace's lock and writes the `clear_cache` transition lines; the admin socket writes one `event=workspace_cache_clear` line with the principal and the ticket. A running workspace is refused
  (`workspace_busy`); the answer carries only closed words. Exit 0 cleared, 1 refused or unreachable, 2 usage.
- `cirak workspace delete <workspace id> --ticket <ticket> [--yes] [--socket PATH]` (WS-DELETE-2, task #2049, ADR-038 A14 section 7b) removes one workspace through the same admin socket (the operation `workspace_remove`): the
  closed text of what is kept and what is lost, the workspace's ID typed again (the Bridge checks the typed `confirm` too; `--yes` takes the ID on the command line), then the lifecycle manager's `Remove` (stop, verified export, archive of
  the sessions, delete). One `event=workspace_remove` line with the principal and the ticket; the answer carries only closed words. Exit 0 removed, 1 refused, not confirmed or unreachable, 2 usage. The console's page has the same act behind a typed ID.

### Claude rows of the console for sessions the Bridge did not run (task #1099, rc.7)

- A Claude Code session started in a terminal has no record in the Bridge's own history store (that store holds the turns this Bridge ran). Its row and detail page used to show last
  activity `-`, and its repository on the Overview, whose link was tied to a session with a recorded activity, lost its "Open in VS Code" link. The row's last activity is now the
  **later of** the Bridge's last record and the transcript's **modification time**, which the names-only resolution already carries from an `lstat` (the transcript is never opened,
  ADR-021 A1 section 3.3); the repository link no longer depends on any session having an activity. The title stays the label or the id, and the executions and the transcript stay
  empty for such a session: reading a transcript's content is a decision of ADR-021 A1 and is not changed here (the detail page says so in one line).
- The Claude detail page's working-tree line says why it differs from OpenCode's (`a Claude Code session has no native diff, while an OpenCode session's diff comes from OpenCode itself;
  run git diff in the project folder`): the Bridge runs no git (ADR-023 section 1.3). The OpenCode terminal hint is `opencode attach <harness.opencode.url> --session <id>`, UNVERIFIED
  (read from the OpenCode v1.19.6 source, ADR-037 S1).

### `cirak doctor` (ADR-027 S3)

`cirak doctor [--config path] [--listen addr] [--read-only] [--token-file path] [--from-unit name | --env-file path]
[--smoke]`: read-only diagnostics, safe to paste. It runs everything `config check` runs, always prints the
effective settings with their source, then adds: the token's recorded deadline; a TLS certificate's expiry (a key
only by presence and mode); the live OpenCode reads (`GET /session/status` and `GET /session`: a 401 or 403 is a
credential problem and fails, an unreachable server warns, the version is `unknown`); the admin and dashboard
sockets (private directory, `srw-------`, a stale-socket note) and whether anything listens; each lifecycle root
(owner, `r-x`, readable `.git`) and the overlay directory; duplicate or nested ACL entries and the Claude wrapper
(stat only, its content is never read); and the names of the environment variables in effect.
- Exit `0` all checks pass, `1` warnings or unverified items, `2` a check failed. It starts no listener, writes
  nothing, restarts nothing, and prints no token, password, key, certificate content or free-text provider error.
- **The OpenCode data check (task #1090).** For the service user's OpenCode data directory (`$XDG_DATA_HOME/opencode` when that is an absolute path, else
  `<home>/.local/share/opencode`, the home being the unit's account for `--from-unit`), `cirak doctor` reports: the directory, `opencode.db`, `opencode.db-wal`
  and `opencode.db-shm` with **any group or other permission bit** as `REFUSED` (OpenCode stores every session and message there; the file modes the live install had
  were `0755` and `0644`); `opencode.db` **larger than 2 GiB** as a warning; and **more than 25 % free pages** as a warning, both with the remedy (archive dead sessions,
  delete them after the archive window, then the VACUUM window of "Disk space" under `delete_session`). The page and free-page counts come from the first 100 bytes of
  `opencode.db` (the SQLite header), read-only, no library: a WAL not yet checkpointed is not counted, and a header that is not SQLite, or impossible, is `UNVERIFIED`, never
  guessed. Nothing else in the directory is opened (no `auth.json`, no row); a symbolic link is named and never followed. A missing directory is only a note (a remote
  OpenCode server). **`doctor --fix`** offers `chmod go-rwx <path>? [y/N]` for each such path **owned by the service user** (`--yes`, `--dry-run` as for the private-path fix): the
  group and other bits are removed through the checked descriptor (never through a link), the owner's bits stay (`0755` becomes `0700`, `0644` becomes `0600`), and a path of
  another owner is named and left. The console Health page shows one closed line for it ("OpenCode data": OK, Warning, Refused or Unverified, with no path or size), cached
  for a minute, for the Bridge's own user.
- **The OpenCode user check (ADR-038 Q6 (c), slice H1).** `cirak doctor` prints one `opencode user:` line and `cirak status` prints it when it is a warning or a positive answer. It reads
  **`/proc/net/tcp` and `/proc/net/tcp6`** (read-only, each bounded to 2 MiB, no other file, nothing executed, no network) for a **listening** socket on the port of `harness.opencode.url` (the default port of the scheme when
  none is written) whose address is the URL's loopback address or a wildcard, and compares the owning **uid** with the Bridge's own (`--from-unit`: the unit's account). **A warning, never a refusal:**
  `the OpenCode server at <url> runs as the Bridge's own user (uid N): ...`, naming `docs/deploy/OPENCODE-SEPARATE-USER.md`. Every other answer is an `ok` line that says what was or was not seen: another uid
  (`runs as uid M, not the Bridge's own user`), no listening socket seen from this host, a URL that is not loopback, an unusable URL or port, a table that cannot be read (an IPv6 table that is missing is only ignored). It is
  the doctor's network namespace and uid column only: it proves nothing about file access (the runbook's probes do). A garbled row is skipped, never guessed. The check is off when the table reader is not wired (tests).
  **Exit status (maintainer decision D71, DQ5 option a):** while the server runs as the Bridge's own uid `cirak doctor` ends `result: warnings (exit 1)` **until the server runs as another user**; another uid, or a server the doctor cannot see, is exit 0, and no `doctor.acknowledge` token silences it (a test pins all three).
- **`--from-unit name`** reads what the unit would run with: `systemctl show -p Environment -p EnvironmentFiles -p
  UnsetEnvironment -p User -p Group -p ActiveState -p MainPID -p LoadCredential -p LoadCredentialEncrypted -p
  SetCredential -p SetCredentialEncrypted` (the one command it runs), then the files it names, merged with systemd's
  order (`EnvironmentFile=` overrides `Environment=`; `UnsetEnvironment=` removes). The paths of the files actually
  read are printed, never a value. A missing file is skipped only when its entry is optional (`-`-prefixed); an
  unreadable or unparseable file, a line that is not `NAME=VALUE`, or an unexpanded specifier such as `%d` is an
  **error** that stops the command, never an empty source. Run it as root or as a user that can read every file.
  `--env-file path` is the explicit alternative. The `systemctl show` property formats were taken from systemd's
  documentation, not a live host: UNVERIFIED.
  - **As the unit's user (H6-FIX-2).** Every ownership rule (the config file, the writer lock directory, the
    dashboard and admin socket directories, the lifecycle roots and `config_owner`, the overlay directory, the ACL
    roots) is compared with the uid of the unit's `User=` (its `Group=` for the group bits), resolved through the
    account database, by `stat` only: nothing calls `setuid`. A unit without `User=` is a system unit
    (`systemctl show` without `--user`) and runs as **root**: the checks are made as uid 0 whoever runs the doctor,
    and a directory owned by the doctor's own account is not "owned by the service user". An account that cannot be
    resolved is `REFUSED` by `doctor` **and by `config check --from-unit`** (never `result: clean`, never a fall back
    to the doctor's uid, and the unresolved account is neither root nor anybody). One line says whom the checks are
    made as. For another account than the process the `r-x`/`rwx` of a directory is judged from its own mode bits
    only (owner, then the **primary** group of the unit, then others; supplementary groups are not looked up), and
    the line says its parents are not traversed.
  - **Credentials.** A `*_FILE` value inside `/run/credentials/<unit>/` (also `%d/`, `$CREDENTIALS_DIRECTORY/` and
    `${CREDENTIALS_DIRECTORY}/`) is resolved through the unit's `LoadCredential=<name>:<source>`, and `token.credential`
    and the OpenCode password credential name resolve the same way. The **source** file is checked (a regular file,
    owned by root or the service user, no access for others and no group write: `0600`, `0640`, `0400` and `0440`
    pass) and reported "via LoadCredential"; a TLS key or certificate is read from its source. A credential that
    `SetCredential=`, `SetCredentialEncrypted=` or `LoadCredentialEncrypted=` supplies is "managed by systemd, not
    checked" (`UNVERIFIED`), and one that no directive declares is `REFUSED`, and so is a path inside the credentials directory that is not one clean
    credential name (`..`, a sub-path). No value is read for the output.
  - **Listening.** A failed connect to the listen address never says "not running" for an `active` unit: it says the
    unit is active (`MainPID`), the class of the failure (connection refused, timed out, unreachable) and what
    `/proc/<MainPID>/net/tcp` says (the process listens on that port in its own network namespace, or has no listener
    there). A unit that is not active is reported with its state.
  - **Discovery** is the start path's own (ADR-027, #600): the doctor prints each candidate that discovery skipped once,
    as `config: skipped candidate <path>: <reason>; continuing` (a per-user `EACCES`/`EPERM`, or `ENOTDIR`), and a
    system-file `EACCES`/`EPERM` is `REFUSED` as the start refuses it. The doctor does not probe the candidates a
    second time.
- **Side by side (ADR-027 section 5 step 3):** with a unit or file source and a config file in use, `doctor` first
  prints a `compare:` table: for every key either side sets, the source's value and the file's value (a secret
  reference as `set`/`unset`, a URL redacted), and `same`, `DIFFERENT`, `ONLY IN THE SOURCE` or `only in the file`. A
  differing guarded pair is `REFUSED` (a start with both refuses it); a setting only in the source (or an inline token the
  file does not carry) is a warning; each says **do NOT remove the legacy lines**. Only when the table shows no
  difference does it say the legacy lines may go after a clean check. No config file in use prints one line saying
  there is nothing to compare. The H5 host migration itself is an operator step: see
  [CONFIG_MIGRATION](deploy/CONFIG_MIGRATION.md); no worker runs it.
- **`--smoke`** makes one bounded `initialize` and `tools/list` call against the **already running** local endpoint
  (a client call: no prompt, no mutation, no listener). The surface must match the configuration: the 12 base tools (the original 11 and `wait_execution`),
  `reply_permission` unless the relay is `off`, `list_catalog` and `create_session` with a lifecycle config (the
  archive trio is allowed with an overlay); a missing tool or a wider surface fails, no answer warns, a token the
  process cannot see is `UNVERIFIED`.


Optional `CIRAK_READ_ONLY=1` preserves the seven tools but returns FORBIDDEN for
send_prompt and interrupt_execution before native mutation. Default/0 preserves
existing write behavior; invalid values fail startup. It is required for the
separate staged private listener while the local Bridge remains a possible
writer; independent processes do not share execution/idempotency state.

## H3 single-writer admission and replay

Same session/key with a different prompt returns `IDEMPOTENCY_CONFLICT`,
`retryable:false` (previously INVALID_INPUT). Identical concurrent requests wait
through admission and return the same execution/message IDs once accepted.
Different keys on an active/uncertain session return SESSION_BUSY (for a `claudecode:` execution, ADR-021, unwired, a refusal for child capacity is also `SESSION_BUSY` with `retryable: true`; its code is a planner decision at wiring). Preflight
rejection is not acceptance; it may be retried after resolving native state.
All seven tool shapes remain unchanged. Caller cancellation while waiting for
admission does not cancel an independently accepted execution. Explicit
interrupt_execution remains authenticated/session-authorized and is forbidden
on read-only instances. See ADR-010 for required host ownership configuration,
nonparticipating native clients and lost restart state. Never interpret a fresh
process's NOT_FOUND as proof that an earlier prompt was not submitted.

## Session admission and writer ownership (ADR-029 A1, D39)

`acl.sessions` is **optional**. The environment form `CIRAK_ALLOWED_SESSIONS` unset or empty is the same as the key
absent (an empty environment value counts as unset, ADR-027 section 1.2).

| Configuration | A session is usable when |
|---|---|
| list present and non-empty | the operator listed its ID **and** its live directory lies under an allowed root: today's conjunction, unchanged |
| list absent | its live directory resolves to its own canonical path under an allowed root whose identity (device, inode) is still the one at startup (**root admission**), decided on **every call** from live native data; nothing is stored, restored or cached beyond one in-flight check |
| list present and empty (`"sessions": []`) | refused by the parser and `config check` ("present and empty"); a value that is set but names no session (for example `,`) is an error, never root admission |

Root admission covers **OpenCode** sessions only: a Claude Code session (`claudecode:<uuid>`) is admitted by the operator
list alone, so the Claude Code adapter cannot start, and `config check` refuses it, without `acl.sessions`.

With root admission, `list_sessions`, `find_sessions`, `list_repositories`, `get_repository` and `list_catalog` build their
candidate set from the **native listing** (`GET /session`), keep only valid OpenCode IDs whose listed directory is lexically
under a root, and then authorize each candidate exactly like a listed session (a per-session read and the per-call
directory check). More than **1000** candidates under the roots fails the call with `INVALID_INPUT`; it never returns a
partial set. `config check` prints the rule as `admission: root` or `admission: acl list (N session(s))`, never a path.

**Writer ownership under root admission.** Single writer per session (ADR-010) holds in both modes. An explicit-list writer
takes the lock of every listed session at start. A root-admission writer cannot (the sessions are not known at start), so
it takes the lock of a session, in the same `CIRAK_WRITER_LOCK_DIR`, with the same file name and flock, at that session's
**first `send_prompt`**, before any native call, and keeps it until it exits. A session another writer owns refuses the
mutation with `FORBIDDEN` ("writer ownership unavailable for this session"); reads never take a lock; a read-only Bridge
takes none. The two modes exclude each other per session in either order: an explicit-list writer cannot start for a
session a root-admission writer owns, and a root-admission writer cannot mutate a session an explicit-list writer owns.
`CIRAK_WRITER_LOCK_DIR` is required for a root-admission writer.

## Mutation audit log (AUDIT-01)

Each `send_prompt` and `interrupt_execution` call writes exactly one structured
`log/slog` line for its outcome, on every return path (validation failure,
read-only denial, authorization failure, manager rejection, acceptance, replay).
Calls that the MCP SDK rejects against the tool input schema (for example a
`session_id` not matching its pattern, an `idempotency_key` shorter than 8, an
empty `prompt` or `execution_id`) never reach the tool handler; SDK receiving
middleware (go-sdk v1.8.0 `Server.AddReceivingMiddleware` on `tools/call`) writes
their single line with `outcome=rejected` and `error_code=INVALID_INPUT`. The
client receives the SDK's untyped tool error (`isError: true`, text
`validating "arguments": …`) rather than a structured `INVALID_INPUT` envelope;
the audit code names that rejection class. From raw arguments only string
`session_id`/`execution_id` values that pass the format checks are logged, and
only a string `idempotency_key` is hashed. Read tools write no audit line. The
message strings and the `accepted` key of the previous lines are kept for
existing journal searches, but `prompt submission accepted=false` now also
counts authorization, argument-validation and schema rejections, which earlier
builds did not log at all (read-only denials keep their own message), so counts
from older journal queries are not directly comparable.

| Key | Values | Notes |
|---|---|---|
| msg | `prompt submission`, `explicit interrupt`, `read-only mutation denied` | read-only denial replaces the other message for that call |
| event | `prompt_submission`, `interrupt` | |
| tool | `send_prompt`, `interrupt_execution` | |
| outcome | prompt: `new`, `replay`, `rejected`; interrupt: `accepted`, `rejected` | `replay` is the execution manager's decision (`SendWithRunnerOutcome`): same session, key and payload returned the existing accepted execution, including callers that waited on a concurrent identical admission |
| accepted | `true`, `false` | `true` exactly when outcome is not `rejected` |
| error_code | typed MCP error code | only when rejected, e.g. `SESSION_BUSY`, `FORBIDDEN`, `IDEMPOTENCY_CONFLICT`, `NOT_FOUND`, `INVALID_INPUT`, `UNKNOWN_OUTCOME`, `UPSTREAM_FAILURE`; `INTERNAL` if the call panicked |
| session_id | `opencode:ses_…` | omitted when the input was not a well-formed session ID; for interrupt, taken from the execution once found |
| execution_id | 32 lowercase hex | omitted when unknown; a client-supplied value is logged only if it has the manager's format |
| idem | 12 lowercase hex | prompt only: first 12 hex characters of sha256(idempotency_key); never the raw key |
| model | exact `provider/model` or Claude alias/full name | prompt only: the effective model (OpenCode or Claude), after the allowlist/default; never a provider key |
| agent | exact agent name | prompt only: the effective OpenCode visible primary agent, after the allowlist/default |
| preamble | `true` | prompt only, ADR-033 S4: present when the constant instruction preamble was appended (the first execution of a session of a `trust_instructions` project; a replay of that execution carries it too); omitted otherwise. `prompt_bytes` stays the length of the operator's prompt |
| admitted_by | `acl`, `root` | ADR-029 A1: the rule that admitted the request (`acl`: the session is in the operator list; `root`: no list, admitted by its live directory under a root). Present once the session gate and the workspace check passed (so also on a later rejection such as `SESSION_BUSY`); absent for a request refused before that. Never a path. |
| principal | configured remote principal, or `local` | `local` for loopback-token mode, which has no named principal |

Never logged: prompt text, history, result text, tokens, headers, raw
idempotency keys or other secrets. Synthetic examples (default handler, timestamp prefix omitted):

```
INFO prompt submission event=prompt_submission tool=send_prompt outcome=new accepted=true session_id=opencode:ses_example execution_id=0f1e2d3c4b5a69788796a5b4c3d2e1f0 idem=06a48394d463 principal=operator
INFO prompt submission event=prompt_submission tool=send_prompt outcome=replay accepted=true session_id=opencode:ses_example execution_id=0f1e2d3c4b5a69788796a5b4c3d2e1f0 idem=06a48394d463 principal=operator
INFO prompt submission event=prompt_submission tool=send_prompt outcome=rejected accepted=false error_code=SESSION_BUSY session_id=opencode:ses_example idem=9c1e4b7a52d0 principal=operator
INFO explicit interrupt event=interrupt tool=interrupt_execution outcome=accepted accepted=true session_id=opencode:ses_example execution_id=0f1e2d3c4b5a69788796a5b4c3d2e1f0 principal=operator
INFO read-only mutation denied event=prompt_submission tool=send_prompt outcome=rejected accepted=false error_code=FORBIDDEN session_id=opencode:ses_example idem=3a7d0c1f9e44 principal=operator
```

Limits: `new` means the manager admitted a new execution, not that the native
harness accepted or completed it; use execution status/result. Audit state is
per Bridge process, like idempotency state (ADR-010). `idem` is a 48-bit
correlator, not a secrecy guarantee: a low-entropy key can be guessed from it, so
clients should use high-entropy keys. Lines are written before the MCP response
is returned; a crash between decision and log write loses the line.

The SDK has a second pre-handler rejection path: arguments that pass the input
schema but fail to unmarshal into the tool's argument type (go-sdk v1.8.0
`mcp/server.go:412-415`) return the raw decoder error text as the untyped tool
error, and the audit records them the same way, as one line with
`outcome=rejected` and `error_code=INVALID_INPUT`. Requests whose JSON-RPC params
cannot be decoded at all never reach the audit middleware (the tool name is
unknown), so they write no audit line; this path is untested.

## ADR-042 M0: the owner seam and the machine field (task #2192)

ADR-042 section 9 and 11, slice M0, with no machine and no link: one fixed owner for everything that exists, and no behaviour changes for one user.

- **The owner.** It is the constant `default` (`internal/owner`). `owner.OwnerOf(subject)` is the one lookup: today it returns `default` for any principal, identity or id. The second person will be a change of its source.
- **The records.** The workspace record (`workspaces.json`), the project (`projects.json`), the profile (`profiles.json`) and the session record (the archive entry of `overlay.json`) each gain an optional `owner`.
  - Absent means `default`, and so does `default` itself.
  - This release never writes it, so every file keeps the bytes rc.24 writes. For `overlay.json` that includes the sum.
  - Any other value is a second owner, refused with the closed reason `owners_not_supported`:
    - the workspace or profile file does not load (fail closed);
    - a project entry is ignored with a warning, like every entry the registry refuses;
    - an archive file does not load.
  - The registry's `Get` compares the entry's owner with `OwnerOf`.
- **The machine.** The workspace record gains `machine`. Absent is `server` (the only value until M1). It is never written; another machine refuses the file.
- **Audit lines.** Every line of the audit writer (`permission_reply`, `session_delete`, `workspace_transition`, `workspace_bind`) ends in `owner=default`. The writer adds it, so no caller can set it. Every AUDIT-01-shaped line that names a `principal` gets `owner=` next to it: the MCP tool lines, `session_create`, `session_lifecycle`, `project_onboard*`, `workspace_publish`, the admin socket's lines and the remote authentication lines.
- **Templates.** A format 2 template may name `"owner"`: `default` loads, and anything else refuses the file with `owners_not_supported`, at start and by `cirak config check`. Format 1's key list is unchanged, so an `owner` there is an unknown key and is refused too.
- **What rc.24 does with a file of this release:** it reads it unchanged, because the bytes are the same. A file a later release writes with an explicit `owner` or `machine` is refused by rc.24's strict decoders (an unknown field). That fails closed: rc.24 never guesses an owner.
- **Not in M0:** there is no machine record and no pairing code, because both come with M1. Several console login identities (`console.allowed_identities`, the OIDC provider's `identities`) are one person's logins and are left as they are (see the DESIGN-QUESTION of task #2192).

## H3 late-completion contract (ADR-011)

This section supersedes the old frozen-snapshot behavior after monitoring ends.
Tools and input schemas remain unchanged. Only an existing in-memory execution
can be reconciled; there is no arbitrary message-ID recovery/import endpoint.

Optional additive `Execution` fields:

| Field | Meaning |
| --- | --- |
| `unresolved.reason` | `MONITOR_EXPIRED`, `SUBMISSION_UNCONFIRMED`, `OBSERVATION_UNAVAILABLE`, `ABORT_UNCONFIRMED`, `IDENTITY_MISMATCH` or `MANAGER_CLOSED`. For a `claudecode:` execution (ADR-021 §3, unwired) three more additive values: `EXIT_UNCONFIRMED` (a result was seen but the child did not exit or its exit could not be confirmed), `PROCESS_ENDED_WITHOUT_RESULT` and `UNKNOWN_OUTCOME` (no named reason: rows 7, 8, 10). The `child_unconfirmed` flag (additive, `claudecode:` only) accompanies the `unknown` verdicts of ADR-021 §3 rows 0, 9, 6a and 6b, the rows whose child may still be alive when the verdict is decided; rows 1s and 9s do not set it (a stdin failure and a Bridge shutdown carry their own reasons, and the guard stays held). It is audit information: the guard release below tests the child's present state, not the flag. |
| `unresolved.since` | UTC time the currently retained uncertainty cause began |
| `unresolved.last_checked_at` | Most recent on-demand evidence attempt, including inconclusive/unavailable reads |
| `monitor_ended_at` | UTC time the bounded background worker exited; never native completion proof |
| `reconciled_at` | UTC time terminal evidence was committed by an on-demand read or explicit-interrupt evidence check |

`unknown` is nonterminal; `ended_at` remains absent without proof. Background
expiry preserves IDs, idempotency and busy guard. Subsequent status/result reads
may promote the SAME execution to completed/failed/interrupted after original
session/workspace/user/assistant-parent/positive-completed-time/final-finish-or-
named-error proof, no correlated unfinished assistant and no pending permission.
A missing native status is acceptable ONLY with that full terminal evidence.
Pending permission remains waiting_for_permission and cannot release the guard.

While the background monitor runs and there is no terminal proof, native
status `busy` or `retry` reports `running`. An absent entry, an explicit `idle`
entry or an unsupported status reports `unknown` with `unresolved.reason =
OBSERVATION_UNAVAILABLE`; explicit `idle` is treated exactly like absent and is
never reported as `running` (#86 finding 3, changed 2026-11-08; earlier builds
reported `running` for an explicit `idle` entry). OpenCode 1.19.4 deletes idle
entries from `/session/status`, so it only ever shows the absent case.

**History read of a reconciliation (BUG-UNKNOWN-BUSY #993).** The probe needs only the turn's own user message and every message after it, so it reads
the native history in bounded pages (newest first, 50 messages a page, at most 40 pages) and stops at the page that holds the user message. The earlier
single unpaged `GET /session/<id>/message` outgrows a long session (the 8 MiB response cap, the 5 s probe window) while the paged read of the same session
keeps working, which left a natively finished turn `unknown` (`native history unavailable`) and the session busy for ever. A turn whose user message lies
beyond the 40 pages is `unknown` (never decided from the newest pages alone), and a failed page read is `unknown`; the guard is held in both. The rule that
only final evidence completes a turn is unchanged (idle is not proof). The first failure of each class per execution is logged once as
`event=history_read_failed class=<response_too_large|beyond_window|timeout|http_status_4xx|http_status_5xx|http_status_other|transport|invalid_response|other>`
(the Bridge's own `execution_id`, no native identifier, no content). Each class is logged once per execution, whatever order the failures come in.
The admission read of `send_prompt` scans the newest 4 pages (200 messages) for an unfinished assistant message, so a session whose
history outgrew the unpaged read stays usable; an unfinished message older than that window is not scanned. The operator release
evidence still uses the unpaged read.

The original unresolved reason/since are retained while late checks remain
inconclusive; the error string gives a sanitized current explanation. Identity
violations return typed FORBIDDEN, never native content. Metadata/permission
read failures cannot establish success or authorize an Abort. Once proven
terminal, clear unresolved and preserve the final snapshot without re-probing.
`ended_at` is now the native completion time, not the time Bridge happened to
observe it; `updated_at` / `reconciled_at` distinguish observation time. This
semantic clarification matters to clients measuring durations or detection lag.

Reconciliation happens AFTER current MCP session/root authorization and original
workspace validation. `Snapshot` is an internal local-only lookup, not a new MCP
tool. Status/result no longer necessarily have zero upstream latency: one probe
is bounded to 5s including global-slot/per-run-gate waits, or a shorter caller
deadline. MCP's preceding authorization metadata request retains the adapter's
10s bound. Concurrent reads coalesce; completed attempts have the poll-interval
cooldown (default 500ms). At most 4 on-demand probes run per manager; at most one
native observation/Abort operation runs for each execution. Queue/request timeout
may return a tool error; it neither releases the guard nor retries Prompt.

The background monitor window is 300s/default 500ms. **A run that is still natively working at the window keeps being followed**
(BUG-UNKNOWN-BUSY #993, changed by OC-RUN #3177): past the window the monitor continues, polling every 5 s instead of 500 ms, up to
`liveness.monitor_max_s` (`CIRAK_LIVENESS_MONITOR_MAX_S`; default 7200, 300 to 28800), **whatever one look says**: a read that failed once, a
status list that leaves the session out for a moment or an idle status without proof never ends it. It ends early, with
`unresolved.reason = MONITOR_EXPIRED`, only when at least three looks in a row, over the no-progress bound (`liveness.no_progress_s`,
default 120 s), found nothing alive: native neither `busy` nor `retry`, no permission pending, no newer write to the run's messages
(or the reads failing). A look that is busy, or in which the newest message moved on, clears the streak. So a turn longer than 5 minutes is `running`, not
`unknown`. `send_prompt` and every execution object say the limit: `monitor_until` (the window, or `monitor_max_s` past it).
A run still working at `monitor_max_s` is `unknown`, `MONITOR_EXPIRED`, as before. `running` here means the native
status is busy. **An unknown run is not locked for good (OC-RUN, ADR-020):** `SESSION_BUSY` names the execution and, for a run whose
monitor is over and whose outcome is unknown, is `retryable: true` and says to call `interrupt_execution` with it. That call reads the native side just now
and, when it says `idle` or absent, nothing is pending and the newest message of the run has not been written to for the no-progress bound,
settles the run as `interrupted` (`ended_at` the last write) and frees the guard, without an Abort; the messages that were left unfinished
no longer refuse the next prompt. While the native side is busy, retrying or has a permission waiting, or when it cannot be read, nothing is settled (Abort, as before).
A run whose monitor is over and that in truth completed becomes `completed` on the next read (late completion, ADR-011). The result summary of
an OpenCode run carries `tool_edits` (completed edit calls and the files they name, counts only) and, when the repository diff of the session shows fewer files
(the work was in a repository inside the session's directory), `edits_note`: "edits by tools: 24 in 9 files; the repository of the session shows 1".
 whether progress is fresh is the separate, report-only `liveness` block. `execution.New` (the smoke tools) keeps the
single 5 minute window. No perpetual reconciliation loop
is created: another bounded attempt requires another read call. Cancelled client
reads cannot cancel accepted native work; Close cancels/joins monitors/probes.
Explicit interruption still requires the authenticated authorized tool, preserves
abort-acknowledgement semantics, and refuses already proven terminal executions.
No automatic permission/interrupt action is added. Native compare-and-abort is
not atomic against nonparticipating direct native clients.

Restart still loses IDs/keys/results; NOT_FOUND after restart is not proof of
non-delivery or successful completion. Reconcile native history using the private
operator ledger before any writer restart or new prompt, as ADR-010/ADR-011 specify.

## ADR-017 report-only liveness (option (a), accepted 2026-11-05)

`get_execution_status`, `get_execution_result` and the replay response of
`send_prompt` may carry an optional, additive `liveness` object on the
execution. Tools and input schemas are unchanged; clients that ignore unknown
fields are unaffected (the execution schema already allows additional
properties). The object is **advisory only**: it never changes `state`,
`error`, `unresolved`, `ended_at` or `updated_at`, never releases the session
guard, never triggers Abort, a resubmission or a new idempotency key, and
`stall_suspected` is never a terminal state and never success.

| Field | Meaning |
| --- | --- |
| `liveness.native_status` | `busy`, `retry`, `absent` (no native status entry, or an explicit `idle` entry, which OpenCode 1.19.4 does not keep) or `unavailable` (this probe's native reads did not all succeed, the observation failed identity checks, or the native type is unrecognized). Claude Code: `busy` while the child runs and `unavailable` after a reader failure; `absent` is never emitted |
| `liveness.retry_attempt` | Native retry attempt; only with `retry` and a well-formed non-negative integer |
| `liveness.retry_next_at` | Native next retry time (from epoch ms; Claude: the receive clock plus `retry_delay_ms`); only with `retry` and a well-formed value |
| `liveness.retry_max` | Claude `max_retries` when the `api_retry` event carries a well-formed value; absent for OpenCode (not exposed) |
| `liveness.last_native_progress_at` | Latest native timestamp among the correlated assistant messages' `time.created`/`time.completed` and recognized parts (text/reasoning `time.start/end`, tool `state.time.start/end`); never after `observed_at`. Unknown, malformed or over-1-MiB parts are ignored |
| `liveness.stall_suspected` | `true` only with a `stall_reason`; always present in the object |
| `liveness.last_look_failed` | OC-UNKNOWN (#3214): present only when native says the run works (`busy`/`retry`) but the last look could not read the history: one closed word (`beyond_window`, `response_too_large`, `timeout`, `transport`, `http_status_5xx`, `other`, ...). The state is then left as it was (never `unknown` for this alone); `native_status` is `unavailable` (the reads of the look did not all succeed) and the rules of a failed read (`unavailable_since`, `HARNESS_UNREACHABLE` after the window, counting classes only) stay; the next good look clears it. A window or depth failure is not a stall. |
| `liveness.stall_reason` | `COMPLETED_WITHOUT_TERMINAL_EVIDENCE` (correlated assistant completed, no `finish` stop/end_turn or named error, native status absent, no pending permission), `NO_CORRELATED_ASSISTANT` (user message present, no correlated assistant, status absent), `NO_PROGRESS` (`busy`, or `retry` whose `next` is past, and no native progress, nor submission, for longer than `no_progress_s`) or `HARNESS_UNREACHABLE` (ADR-017 A2: the probe's first failing native read is a transport/connection error, a read timeout including HTTP 408 or a 5xx, and consecutive probes over the fixed 120 s window each end at such a failure; a 3xx, any other 4xx, a decode failure or over-size response, a local filesystem timeout, a cancellation or an identity mismatch never counts, and a non-counting failure is its own `unavailable` state) |
| `liveness.degradation_reason` | ADR-017 A2 Variant A: `PROVIDER_RETRYING` (native status `retry`, including a healthy retry), `PROVIDER_RETRY_OVERDUE` (the same but `retry_overdue` is true, D32 Q11) or `PROVIDER_ERROR` (an unresolved execution whose native status is not `retry` and that has a typed provider error: a correlated assistant error without terminal proof, or a persisted `retry` part). Independent of `stall_suspected`; a healthy retry is degradation, never a stall |
| `liveness.degraded` | Only the alias: `true` iff `degradation_reason` is present; never a separate state |
| `liveness.retry_overdue` | `true` only with `retry` when `next` is past by more than the larger of 30 s and the NO_PROGRESS threshold, and the current attempt has been observed for at least that threshold. An additional hint: a wedged `NO_PROGRESS` may or may not carry it |
| `liveness.cause_hint` | One closed word: `network`, `rate_limit`, `auth`, `server` or `unknown`. From the structured source (`action.reason`, an `APIError` status code, `ProviderAuthError` or a `retry` part) or the D32 Q5 bounded-text fallback; never the raw text |
| `liveness.cause_source` | `structured` (a structured field, even when it maps to `unknown`), `bounded_text` (only from the closed pattern set) or `none`. The matched text is never authority, never exported and never in audit |
| `liveness.tool` | ADR-017 A2 S2: `{tool_name, running_since}` of the oldest live running tool of the newest correlated assistant. Present only for a `busy` execution or a wedged `retry` with a live running part; absent for a stale part (an `absent` status, or a later completed/error part for the same call). `tool_name` is untrusted display data, at most 64 bytes of `[A-Za-z0-9._-]` or `other`; `running_since` is the native `state.time.start` (OpenCode) or the Bridge receive time of the `tool_use` (Claude), never after `observed_at` |
| `liveness.explanation` | `TOOL_RUNNING_LONG` only: the `tool` object has run at or after `tool_long_s` (default 600 s) on a `busy` execution or a wedged retry. It is an explanation, not a `stall_reason`: it never sets `stall_suspected` and is suppressed with the stall reason by a pending permission. A running tool is not a stall (#2776, D224 (4)): a `busy` execution with a live `tool` is not marked `NO_PROGRESS` for silence, before or after `tool_long_s`, **but only while it can be believed (D231): when the run has been silent for more than three times `tool_long_s` (30 min by default) the mark is back**, and the note says both facts (`a command has been running for 34 min and nothing came since`); any later event of the run clears it (a wedged retry and nothing-running silence keep the mark) |
| `liveness.note` | #2776: one plain sentence for a running `tool`, whole minutes only: `working: Bash, 4 min` before `tool_long_s`, `a command has been running for 12 min` (`a tool (Name) has been running for …` for another tool) from it on. A remark, never a stall; absent without a `tool` |
| `liveness.progress_source` | ADR-017 A2 S4: `native` (OpenCode) or `bridge` (Claude receive clock) |
| `liveness.thresholds` | ADR-017 A2 S3: `{no_progress_s, tool_long_s}`, the operator configuration actually applied (the monitor cap `liveness.monitor_max_s` of #993 is configuration only and is not echoed here). `no_progress_s` is 30–900 s (default 120); `tool_long_s` is 60–3600 s (default 600) and is capped at the Claude `RUN_MAX` when that adapter is on (D32 Q12). The values come from `CIRAK_LIVENESS_NO_PROGRESS_S` / `CIRAK_LIVENESS_TOOL_LONG_S` or the ADR-027 `liveness.no_progress_s` / `liveness.tool_long_s` file keys (the same effective value under the every-key env/file rule; there is no legacy twin). An absent value uses the default and a non-integer, negative or out-of-range value is a startup error naming the variable; `config check` refuses it too. The Claude `RUN_MAX` clamp (D32 Q12) can make the echoed `tool_long_s` lower than the 60 s floor when `CIRAK_CLAUDE_RUN_MAX` is below 60 s. Not a per-execution input |
| `liveness.observed_at` | Bridge time of the probe that produced the object |

ADR-017 A2 also adds `retry_attempt_since` to the execution record (not inside the
`liveness` block): the Bridge time of the first observation of the current retry
attempt. It is report-only memory for `retry_overdue`, cleared when the attempt
number changes, the retry ends or the status is no longer `retry`; like every
execution field it is process-local. S3 adds `unavailable_since` on the same
record (not inside the `liveness` block): the Bridge time of the first native-read
failure of the current window, cleared by a successful probe or by any
non-counting failure.

The A2 provider fields are additive and optional, follow the same report-only
rules (they never change `state`, `ended_at`, `unresolved`, the guard or
idempotency), and a pending native permission suppresses only the stall reason,
not the provider degradation dimension. A retry whose `next` is past with no
progress for longer than the threshold keeps A1's `NO_PROGRESS`/`stall_suspected`,
with a running tool or not; `degradation_reason` accompanies it. The bounded
fallback lowercases at most 4 KiB of the retry message and maps only the closed
pattern set (429/rate limit, 5xx/overloaded, DNS/TLS/connection, 401/403,
timeout); a text matching no pattern stays `unknown` with `cause_source: none`.
Pattern groups resolve in the order `rate_limit` > `auth` > `server` > `network`
(the first matching group wins); a textual `timeout` maps to `network`, while a
structured HTTP 408 still maps to `server` (A2.5).
It is report-only and adds no native read or write. The accepted A2 amendment
adds `HARNESS_UNREACHABLE` as the only new `stall_suspected`-true `stall_reason`;
S3 emits it only after the fixed 120 s native-read failure window, with
`unavailable_since` on the execution record. `unavailable_s` is fixed at 120 s
and is not operator-configured.
`TOOL_RUNNING_LONG` is not a `stall_reason`; it is the `explanation` of a
running tool (S2), emitted only with the `tool` object and never with a pending
permission.

Claude Code (ADR-017 A2 S4, A2.7): the stream has no status endpoint. A
correlated `system/init` starts `native_status=busy` on the Bridge receive clock
(`progress_source=bridge`); `system/api_retry` is `PROVIDER_RETRYING` with
`retry_attempt`/`retry_max`/`retry_next_at=receive+retry_delay_ms` and the A2.5
cause (`error_status` null or a present `no_response` → `network`); a later event
clears it; a retry whose next is past with no progress beyond `no_progress_s` is
`NO_PROGRESS`. An assistant `tool_use` (with its id) is the `tool` object
(`running_since` = receive time); it joins the live tools of the run (a later
assistant message does not end it, at most 64 are kept) and, while one is live, silence
is not `NO_PROGRESS` until three times `tool_long_s` have passed with no event of the run (#2776, D231); the matching
`tool_result` clears it; at `tool_long_s` the `TOOL_RUNNING_LONG` explanation
appears. A stdout read error while the child is alive is the only Claude reader
failure that counts toward `HARNESS_UNREACHABLE`; a decoder bound, an
`Undecodable` line, an ADR-021 terminal row (cap, exit grace, aborted, exit) or
an `api_retry` never counts. After a cap/exit-grace latch the block is cleared,
never `busy`/`TOOL_RUNNING_LONG`. No argv change.

The object is computed from the native reads the background monitor and the
bounded on-demand reconcile already make (metadata, status, history,
permissions); no native read or write is added. It is refreshed by each such
probe, so between probes it may be up to one probe interval old (see
`observed_at`). A pending native permission never produces suspicion. It is
absent before the prompt is submitted and on terminal executions. Like all
execution records it is process-local: a restart loses it with the execution
(NOT_FOUND), and old idempotency keys must still never be reused. The NO_PROGRESS
threshold (2 minutes) is fixed in this release, so a long native step without
part updates can be reported as suspected. Native timestamps come from the
OpenCode clock and are compared with the Bridge clock: a native timestamp later
than `observed_at` is ignored, so if the OpenCode clock runs ahead of the Bridge
clock, real progress can be ignored and a false `NO_PROGRESS` suspicion can appear
(advisory only, like every suspicion). Recovery from a suspected stall stays
the ADR-010 fenced procedure; ADR-017 §4 lists what the R5 supervisor records,
and the supervisor may surface suspicion to a human but must not act on it.

## ADR-018 report-only permission rejection (option (d) on (a), accepted 2026-11-06)

`get_execution_status`, `get_execution_result` and the replay response of
`send_prompt` may carry an optional, additive `permission_rejection` object on
the execution. Tools and input schemas are unchanged. The object is
**report-only and never proof of an outcome**: it never changes `state`,
`error`, `unresolved`, `ended_at` or `updated_at`, never releases the session
guard, never triggers Abort, a native permission reply, a resubmission or a new
idempotency key. **The supervisor must not act on it automatically**; it may
show it to a human. After a native rejection the execution stays as option (a)
decides (`unknown`, guard held; ADR-010 fenced recovery).

| Field | Meaning |
| --- | --- |
| `permission_rejection.observed_at` | Bridge time of the probe that produced the object |
| `permission_rejection.tool` | Native tool name of the rejected tool part (`[A-Za-z0-9_.:-]{1,64}`) |
| `permission_rejection.tool_call_id` | Native `callID` of that tool part (`[A-Za-z0-9_.:-]{1,128}`) |
| `permission_rejection.basis` | `native_event` or `persisted_text_only` (below) |

The object is present only when the persisted native evidence matches
ADR-018 §3(b) items 2-3, all of which must hold:
- the latest correlated assistant message is completed, has `finish:
  "tool-calls"` and no error;
- no other correlated assistant is as late, completed later or unfinished;
- it has exactly one tool part with `state.status: "error"`, whose
  `state.error` is byte-equal to OpenCode's `RejectedError` text ("The user
  rejected permission to use this specific tool call."). A `CorrectedError`
  text never matches;
- no tool part is `pending` or `running`.

It is absent when any of these fails or is unparseable, while a native
permission is pending (`waiting_for_permission`), when the probe's reads fail,
and on terminal executions.

- **`basis: "native_event"`**: additionally, this Bridge process's in-memory
  permission observer saw the request asked with a verified binding to this
  execution and resolved by a native `reject` reply for the same assistant
  message and tool call, with no gap, fence, conflict or unattributed state
  (§3(b) item 4). It is still not a terminal state and still not proof that a
  human rejected this request: a cascade-rejected request also gets a `reject`
  reply.
- **`basis: "persisted_text_only"`: untrusted.** Only the persisted message
  shape matched. The same text can come from instance disposal, a cascade
  reject, or any tool, plugin or MCP server error with that message.

**Current limitation:** the permission observer is not wired into the running
Bridge, so production reports only `persisted_text_only`.

The object is computed from the native reads the monitor and the bounded
on-demand reconcile already make, plus the observer's memory; no native read or
write is added. Like all execution records it is process-local: a restart loses
it with the execution. Pending-permission detail (ADR-018 §5) is PROPOSED and
not implemented.

## ADR-020 operator guard release (option (b), accepted 2026-11-08)

A guard stuck on `unknown` can be released for **one** session by the operator,
on the host, without a Bridge restart. This is **not** an MCP tool: the eleven
tool names and their schemas are unchanged, there is no TCP or HTTP listener for
it, and the remote connector cannot reach it. The Chat principal can never
release a guard.

**Admin socket.** Set `CIRAK_ADMIN_SOCKET` to an absolute path. The writer
opens it after it acquires writer ownership (ADR-010); read-only ingress never
opens it (the variable is ignored, with one log line). Startup fails unless the
parent directory is owned by the service user with mode exactly `0700`. A stale
socket at the path is replaced only if it is a socket owned by the service user;
any other file there fails startup. The socket is created with `net.Listen` and
only then set to mode `0600`; for that short window it has the process umask's
mode. The real fence is the `0700` parent directory owned by the service user:
nobody else can reach the socket path at all, so the `0600` mode is a second
layer, not the primary one.
Each connection must come from the service user's UID (`SO_PEERCRED`); root uses
`sudo -u <service user>`. One newline-delimited JSON request per connection, at
most 4096 bytes **including the terminating newline** (a line of 4095 bytes
plus the LF is accepted, 4096 bytes plus the LF is refused as `request too
large`; pinned by `TestRequestLimitCountsTrailingNewline`), read within 5 s; the
connection is closed after 60 s. At most 4 connections are served at once: a
fifth is refused at once, without reading from it, with the retryable
`TOO_MANY_CONNECTIONS` (fail-closed; nothing is queued and no release is
attempted). Unknown JSON fields are refused, so no free-text reason can be sent.
Unset variable: no socket, no release path.

**Trust boundary.** The client (`cirak admin release-guard`) does not check who
owns the server end of the socket; it relies on the `0700` directory. A
same-UID attacker (another process running as the service user) is out of scope:
it can already read the service's secrets and drive the Bridge directly. Two
consequences of the same boundary are accepted, not defended: such a peer can
hold all 4 slots (each until the 5 s read bound) and reopen them indefinitely,
so the operator can be locked out of the admin socket while it does; and every
refusal writes one audit line, so a flood of connections grows the journal at
the rate of connections. The cap is checked before the UID check, so a peer of
another UID that could reach the socket (the `0700` directory prevents that)
would be answered `TOO_MANY_CONNECTIONS` rather than `FORBIDDEN` while the
server is full; either way nothing is read from it and no release is attempted.

**CLI** (same binary, runs as a client and needs none of the server's secrets):

```
sudo -u <service user> env CIRAK_ADMIN_SOCKET=<path> \
  cirak admin release-guard --session opencode:ses_<id>|claudecode:<uuid> --execution <execution_id> --ticket <ticket> [--allow-missing-user-message]
```

`--socket <path>` overrides `CIRAK_ADMIN_SOCKET`. `--ticket` is required and
must match `[A-Za-z0-9._-]{1,64}`. The command prints the JSON response and
exits `0` when released, `1` when refused or the socket is unreachable, `2` on
a usage error (also for a bad ticket, checked before connecting).

**Claude Code sessions (ADR-021 slice 4, D14 Q8; defined, not served).** The same operation
accepts `--session claudecode:<uuid>` (canonical lowercase UUID). Its preconditions replace the
native reads, which do not exist for this harness, and all are checked by the Bridge: (1) the
guard of the session is held by exactly this execution; (2) the execution is `unknown` with a
decided verdict; (3) its child is **confirmed exited**: the run's `Wait` returned a known
status (an unknown `Wait` confirms nothing), the run's pipeline has ended and the child's
process group has no member left; (4) after the settle interval (default 5 s) the same facts
hold again, one re-check in place of the two reads. Any unknown fails closed with a typed
error: `INVALID_INPUT` (not the holder, not `unknown`), `SESSION_BUSY` (child not confirmed
exited, group not empty), `UPSTREAM_FAILURE` (group check failed), `UPSTREAM_TIMEOUT`
(cancelled during the settle) or `UNKNOWN_OUTCOME` (manager closed). The release never changes
the execution's state, reason, verdict or history and sends no signal (no SIGKILL exists
anywhere). `--allow-missing-user-message` does not apply and is refused. While no Claude Code
Executor is constructed in production (it is not), every `claudecode:` request is refused with
`INVALID_INPUT` "claudecode sessions are not enabled" and one audit line. Response: `outcome`,
`session_id`, `execution_id`, `claude_evidence` (`harness`, `native_read: false`, `row`,
`exit_class`, `child_exited`, `group_empty`, `rechecked`, `settle_ms`, `guard_released_at`) and
`error`. The one audit line carries `harness=claudecode`, `child_exited`, `group_empty`,
`rechecked`, `row`, `exit_class`, `settle_ms`, `ticket`, `principal`, and none of the
native-read keys.

Response:

| Field | Meaning |
| --- | --- |
| `outcome` | `released` or `refused` |
| `session_id`, `execution_id` | echoed only when well formed |
| `evidence.native_read` | whether a native read happened |
| `evidence.native_state` | `absent`, `idle`, `busy`, `retry`, `unknown` (last read) |
| `evidence.unfinished`, `evidence.permission_pending` | from the last read |
| `evidence.correlated_user` | `found` or `absent` |
| `evidence.settle_ms` | settle interval used (5000) |
| `evidence.guard_released_at` | Bridge time of the release (released only) |
| `error` | the typed error (`code`, `message`, `retryable`) when refused |

**Preconditions, all checked by the Bridge** (the operator's word is not
enough):
1. the guard of the session is held by exactly this execution (compare-and-swap);
2. the execution is `unknown` and its background monitor has ended;
3. a fresh native read, holding the execution's `x.op` token: identity and
   workspace check before and after the reads, native status absent or `idle`,
   no unfinished assistant anywhere in the full history (F-5 predicate), no
   pending permission for the session;
4. the correlated user message exists, or `--allow-missing-user-message` was
   given (the lost-Prompt case; audited);
5. after a 5 s settle interval, during which `x.op` is **not** held (status
   polls and interrupts proceed normally), checks 1-2 are repeated, then a
   second read repeats check 3-4 and must show the same message IDs and the same
   status;
6. a final compare-and-swap and state check under the run and manager locks,
   still holding `x.op`, then the guard is deleted.

**Failure codes:**

| Code | When |
| --- | --- |
| `INVALID_INPUT` | malformed or oversized request, unknown field, bad ticket, bad session or execution ID, guard not held by this execution (including a newer execution holding it), execution not `unknown` or monitor still running, correlated user message absent without the override |
| `SESSION_BUSY` | native status `busy`, `retry` or unsupported; unfinished assistant; pending permission; native evidence changed during the settle interval |
| `FORBIDDEN` | peer is not the service UID; session identity or workspace changed |
| `UPSTREAM_TIMEOUT` | a native read or workspace check did not complete within the 5 s bound (retryable); also when the request's context is cancelled or expires during the 5 s settle sleep (the caller went away or the 60 s connection bound passed; nothing is decided, the guard is kept, `evidence.settle_ms` is set because the failure is after the first read) |
| `TOO_MANY_CONNECTIONS` | more than 4 admin connections at once; refused before any read (retryable, admin socket only) |
| `UPSTREAM_FAILURE` | a native read failed (retryable) |
| `UNKNOWN_OUTCOME` | the manager is shutting down |

Every refusal leaves the guard and the execution unchanged.

**Effect.** Only the guard is deleted and the additive execution field
`guard_released_at` is set. `state`, `error`, `unresolved`, `ended_at`,
`updated_at`, idempotency keys, fingerprints and the ADR-010 lock files are
unchanged. The old key still replays the same `unknown` execution and never
submits again; a different payload with it still conflicts. A new key goes
through the normal admission preflight. ADR-011 promotion of the old execution
remains possible; its guard delete is conditional on the guard still naming that
execution, so it never removes a newer execution's guard.

**Audit.** Exactly one AUDIT-01 line per request, on every return path,
including refused peers and malformed requests:

| Key | Values | Notes |
| --- | --- | --- |
| msg | `guard release` | |
| event | `guard_release` | |
| tool | `admin` | never an MCP tool name |
| outcome | `released`, `refused` | |
| accepted | `true`, `false` | `true` exactly for `released` |
| error_code | typed code above | refused only |
| session_id, execution_id | as in AUDIT-01 | only when well formed |
| native_state, unfinished, permission_pending, correlated_user | as in the response | only when a native read happened |
| settle_ms | integer | only when the settle interval was used |
| allow_missing_user_message | `true` | only when the override was requested |
| ticket | `[A-Za-z0-9._-]{1,64}` | only when valid; an invalid ticket is refused and never logged |
| principal | `admin:uid=<n>` | peer UID from `SO_PEERCRED`; `admin:uid=unknown` if it could not be read |

No free text, no prompt or history content. Synthetic examples:

```
INFO guard release event=guard_release tool=admin outcome=released accepted=true session_id=opencode:ses_example execution_id=0f1e2d3c4b5a69788796a5b4c3d2e1f0 native_state=absent unfinished=false permission_pending=false correlated_user=found settle_ms=5000 ticket=OPS-1234 principal=admin:uid=998
INFO guard release event=guard_release tool=admin outcome=refused accepted=false error_code=SESSION_BUSY session_id=opencode:ses_example execution_id=0f1e2d3c4b5a69788796a5b4c3d2e1f0 native_state=busy unfinished=false permission_pending=false correlated_user=found ticket=OPS-1234 principal=admin:uid=998
```

**Limits.** The release cannot prove what happened to the original prompt; it
makes the operator's decision explicit, local, audited and per session. The
override leaves a residual double-submission risk if a lost Prompt arrives late.
The settle interval is a heuristic, not a native lease. Like all execution
records, `guard_released_at` is process-local. Token rotation (ADR-019) still
needs a restart. Live acceptance (ADR-020 §4) is not yet recorded.

## ADR-021 Claude Code harness contract (served only when enabled; default off)

Accepted ADR-021 (D12/D14), wired by the wiring slice **behind one explicit operator
configuration**. With no `CIRAK_CLAUDE_COMMAND` (the default) nothing here is served: a
`claudecode:` session ID is refused `INVALID_INPUT` "not enabled" for every tool, the 11-tool set,
every OpenCode response and every OpenCode audit line are byte-identical to a build without the
adapter, and `cirak admin release-guard` refuses `claudecode:` IDs. With it, the Bridge builds the
adapter at startup or refuses to start (no partial enablement; see "Enabling" below). A read-only
ingress never enables it. Tool names, input fields and output fields of the eleven original tools do not change (`wait_execution`, ADR-034 S1, is added to them: twelve base
tools, thirteen with `reply_permission` under the default `reject_only` relay).

**Enabling.** `CIRAK_CLAUDE_COMMAND` (absolute path of the root-owned wrapper) turns the adapter on and
then requires `CIRAK_CLAUDE_SESSIONS` (allowlist file, mode 0600), `CIRAK_CLAUDE_VERSIONS` (exact
`claude_code_version` list, no default), `CIRAK_CLAUDE_HISTORY_DIR`, `CIRAK_CLAUDE_HOME` (the Claude
service user's HOME for the child), `CIRAK_CLAUDE_MODEL` and the existing `CIRAK_WRITER_LOCK_DIR`;
optional: `CIRAK_CLAUDE_LANG`, `CIRAK_CLAUDE_MAX_TURNS` (1..1000, default 20),
`CIRAK_CLAUDE_MAX_BUDGET_USD`, `CIRAK_CLAUDE_RUN_MAX` (1s..24h, default 15m). Every `claudecode:` session
must be in the allowlist file **and** in `CIRAK_ALLOWED_SESSIONS`. Any other `CIRAK_CLAUDE_*` value without
the command, or an unusable value with it, stops the start with an error. The writer lock of a
`claudecode:` session is taken once, by the adapter; the OpenCode writer takes only the other IDs.

**Routing (exact ID only, no discovery beyond the allowlist).** `list_sessions` and `find_sessions` list the
allowlisted, ACL-authorized Claude sessions with the OpenCode ones (sorted by session ID; a Claude session
carries no repository, workspace or parent, so those filters never match it); `get_session`,
`read_session_history`, `send_prompt` and `get_harness_capabilities` take a `claudecode:` ID;
`get_execution_status`, `get_execution_result` and `interrupt_execution` route by execution ownership. An ID
outside the allowlist is `NOT_FOUND` (no child is started), outside the ACL `FORBIDDEN`; the execution tools re-check the execution's session the same way. `list_catalog`
(ADR-022) still omits Claude sessions. `get_session` state: `running` while a child runs, `unknown` while an
unknown or unreaped execution holds the guard, otherwise `idle` (only "the Bridge holds no guard and runs
no child"; weaker than OpenCode's `idle`).

- **Session ID.** `claudecode:<lowercase 8-4-4-4-12 hex UUID>` in the same `session_id` field
  (an `anyOf` of the two patterns, see "Input JSON Schema"). Claude sessions are advertised to
  all clients (D14 Q2). A strict old client that validates against the OpenCode pattern only
  would reject the new form; the contract version is bumped when it is served.
- **Session fields.** `harness: "claudecode"`, `native_id` = the UUID, `title` = the allowlist
  label, `directory` = the root, `state` per ADR-021 §6.
- **Execution fields.** `session_id` is `claudecode:<uuid>`; `message_id` is the Bridge's own
  opaque execution-scoped ID (the CLI exposes no user message ID); additive optional
  `permission_denials`, `liveness` (not served yet), `child_unconfirmed` (rows 0, 9, 6a, 6b only, see
  `unresolved.reason` above), `cost_usd_reported` (informational, never used for correctness)
  and `exit` (`class` only: `zero`, `nonzero`, `signal`, `unknown`). `permission_denials` is a list of
  `{tool_name, input}` (a bounded, redacted summary). **`liveness` is defined but not served yet.** Additive optional `left_processes` (D122, ADR-038 A8 section 6a): an integer, how many
  processes a **work** run left behind in its workspace's container (a dev server, `nohup`, `setsid`) when the run ended as proven; omitted when none stayed and for every other run; never a
  name or a command line. Additive optional `out_of_memory` (task #2753, D219 (6)): `{limit_mib, sentence}`, set when the container runtime saw an out-of-memory kill of the
  workspace's container during the run (a process the run started, or the run itself, whose `error` then also says `workspace_out_of_memory`); `limit_mib` is the workspace's memory
  limit then (omitted when not known) and `sentence` the plain words with the way to the limit ("It ran out of memory (2 GB): ..."). Never set from an exit status of 137 alone;
  omitted for every other run.
- **Unresolved reasons.** Existing: `MONITOR_EXPIRED`, `SUBMISSION_UNCONFIRMED`,
  `ABORT_UNCONFIRMED`, `IDENTITY_MISMATCH`, `MANAGER_CLOSED`. Additive for this harness:
  `EXIT_UNCONFIRMED`, `PROCESS_ENDED_WITHOUT_RESULT`, `UNKNOWN_OUTCOME` (no named reason).
- **Errors.** Unchanged enum. A history store or size refusal is `UPSTREAM_FAILURE`
  (`retryable: false`); there is no `INTERNAL`. A child-capacity refusal is `SESSION_BUSY` with
  `retryable: true` (its code stays a planner decision at wiring).
- **`read_session_history`.** Bridge-normalized messages (each record becomes one message whose `role` is
  `user` for a turn start, `assistant` for an assistant block, `tool` for a tool result and `system` for the
  rest, with one part: the record's API projection) plus the additive `source: "bridge_record"`,
  `history_complete`, `first_recorded_at`, `history_truncated`; `limit` returns the newest N (default 5,
  `parts` as for OpenCode, ADR-034 S3), a `before` cursor is refused `INVALID_INPUT`; the 8 MiB response bound is unchanged. The Bridge's own record exists only for turns the
  Bridge ran (ADR-021 §5); for a session it did not run, D70 reads the native transcript instead (below). `get_execution_result` returns the same views as for OpenCode (default `summary`; the own turn's messages with `view=full`).
- **`get_harness_capabilities` (ADR-012) block for Claude.** `harness: "claudecode"`,
  `version` (the version last seen in `init`), `capabilities` (the init tool list, verbatim,
  informational) and Bridge facts, each "declared by the Bridge", not probed from the CLI:
  `resume_exact_id: true`, `native_lock: false`, `history_source: "bridge_record"`,
  `permission_relay: false`, `interrupt: "sigint_then_sigterm"`, `active_terminal_control: false`,
  `session_creation: false` with `session_creation_reason` stating the ADR-021 A1/D41 dependency
  (no Claude creation is offered until the single-user mode lands; use an existing `claudecode:`
  session), `read_only_tools` (CHAT-TRUTH #2750: THIS session's truth: `false` for a session of a workspace with rights `work`, which writes files and runs commands; also `false` with rights `unknown`, and `capabilities` is then only what every session has), `rights` (`read`, `work`, or `unknown` for a STOPPED workspace whose record or template cannot be read: a stopped workspace is answered from its template's rights, FIX-2767, absent when the session is no workspace's), `capabilities` (this session's tools: `Read`, `Glob`, `Grep`, and with rights `work` also `Edit`, `Write`, `Bash`) and `by_condition` (every case by its condition: `[{when, capabilities}]`). `models_reason` (optional string, additive; MODEL-PER-AGENT, D225: present when `harness.claude.models` is not set, absent when it is): what
  may be named then. `models` is the closed set of Claude Code's own aliases `default`, `opus`, `sonnet`, `haiku` and `default_model` is `default`, which
  is what runs when no model is said (the configured model, or in single_user mode no `--model`: the CLI's own default for the account); the reason names the aliases and that `harness.claude.models` names others (full names, `best`, `opusplan`, the `[1m]` forms). With a list, `models` is that list and only its entries may be named.
  With no list, a prompt that names the configured model's own full name (the one `claude` runs with) is refused by MCP, because that name is not an alias, although the runner would accept it; this is unchanged behaviour (name `default` for it, or set `harness.claude.models`).
- **Interrupt.** `interrupt_execution` keeps its contract. For Claude it is SIGINT, a bounded wait
  (default 10 s), SIGTERM, a bounded wait (default 5 s), then the Bridge stops signalling and the
  execution is `unknown` with `child_unconfirmed`; there is no SIGKILL, ever (removing a stuck
  process is an operator action).
- **Guard release.** Operator-only, through the admin channel (ADR-020 extension above). There is
  no automatic release for an `unknown` Claude execution. A **known wrapper exit does not free the guard
  while the child's process group still has a member** (the CLI behind `sudo` may still run): the run
  is `unknown` (row 6a with a result, row 10 without) and the operator release requires an empty group.
  An empty group does not prove that a `setsid`/detached descendant is gone.
- **Audit.** AUDIT-01 gains optional keys only (`harness`, `interrupt_reasons`,
  `late_lines_after_verdict`, `late_result_seen`, and the Claude release keys above); never
  prompt text, keys, tool input or line content.

**Model asked and model ran (MODEL-PER-AGENT-2, #3017).** An execution's `model` is the model it was ASKED to use; `model_ran` is what the harness's stream said ran (`system/init` `model`, then the main conversation's assistant `message.model`; a subagent's message is not counted), `model_ran_short` its readable form ("Opus 5.6") made by a rule, and `model_from` says whether the asked model came from this `prompt` or from the `agent`'s kept one. Each of `model_ran`, `model_ran_short` and `model_from` is absent when unknown: the asked model is never shown in place of the one that ran. `get_session` (Claude Code) and the agents of `list_catalog` carry `model`, `model_ran` and `model_ran_short` from the workspace record, which only the Bridge writes (the ran model is that of the last run whose stream named one). `create_session{model}` (claudecode, from the same closed list as a prompt's `model`) sets the agent's model; a prompt's `model` replaces it once the prompt is accepted. The answer's `model` is there only when the Bridge kept it with an agent of a project's workspace (layout 2); where it cannot be kept (a session opened by `root`, a layout 1 workspace, a record that cannot be written) `model` is absent and `model_note` says the model is not kept for this session: name `model` in each prompt. Nothing is held for such a session, so no other session in the same directory ever sees it.

## H4-A additive discovery contracts (not deployed)

- `list_repositories {}` -> `{repositories:[{repository_id,common_directory}]}`.
- `get_repository {repository_id}` -> one visible repository; otherwise NOT_FOUND.
- `find_sessions {repository_id?,workspace_id?,parent_session_id?,limit?,offset?}`
  -> `{sessions:[],next_offset?}`. Default 50, limit <=200, offset <=1000; session-ID
  order. Registry maximum 1000 ACL entries, 10s total deadline. Filters never grant
  authority and cannot accept a client directory. Results can change between reads.
- `get_harness_capabilities {session_id}` -> harness_instance_id, primary_agents,
  subagents, native_delegation (`unknown`), child_session_inspection and
  native_session_creation (installed endpoint declarations), bridge_session_creation
  (`false`), evidence and conditional guidance. This tool requires session ACL and
  workspace authorization before reading the native inventory/specification. For a
  workspace-bound session (non-empty `native_workspace_id`) it returns
  `INVALID_INPUT` (`retryable:false`, message "unavailable for workspace-bound
  sessions") without any `/agent` or `/doc` request (H4A-F2-FOLLOWUP).
- `read_session_history` retains session_id and messages; optional limit (1–200)
  and before (opaque native cursor, <=2048 URL-safe characters) page the native
  history; optional next_cursor comes from X-Next-Cursor. No promised numeric
  total, snapshot consistency or synthetic cursor; an upstream server ignoring the
  limit fails closed.
- **ADR-034 S3 (D53), a breaking change:** the history is always a bounded page.
  `limit` defaults to **5** (the former "omit both inputs for the whole list" path
  is removed) and `parts` defaults to **`text_only`**: a text or reasoning part
  keeps `{id, type, text}`, a tool part keeps `{id, type, tool, status}` (no input,
  output, error, title, metadata or time), every other part keeps `{id, type}`, and
  a part that does not decode becomes `{type: "unknown"}`. Messages and their
  `info` (including `info.error` and `info.finish`) are never dropped.
  `parts=all` returns the raw native parts (an explicit opt-in). For `claudecode:`
  sessions the same defaults apply to the newest records; `text_only` drops a tool
  result's `content` and a `tool_use` block's `input` and keeps the prompt, the
  block text, the tool name and id and the turn-end fields. `get_execution_result`
  is not a history page and keeps its own messages unchanged.

### ADR-033 S1: `list_projects` (read-only; registered only when configured)

`list_projects {}` (no input; the schema is the empty closed object) -> `{projects: [{name, remote, harnesses, trust_instructions, state, created_at, steps?, room?}], count, limit, workspaces?}` (`steps` is the ADR-033 S3 per-harness step, below), sorted by
`name`, where `remote` is `<org>/<repo>`, `harnesses` a subset of `opencode` and `claudecode`, `state` one of `registered`, `cloning`, `cloned`, `clone_failed`, `session_ready`,
`paused` and `limit` is `projects.max_projects`. It is **read-only and additive**: it clones nothing, opens no network connection, reads no credential and lists no session; it
never shows a path, a URL, the organisation allowlist or the credential file. It is registered only when the projects keys below are set, so a deployment without them lists the
same tools as before (with them, `doctor --smoke` expects it). The registry is a Bridge-owned `0600` file `projects.json` in the `0700` directory `projects.registry_dir`, written
atomically (temp file, fsync, rename, directory fsync) and opened through an `os.Root`; an unsafe or malformed file is a startup refusal, and an entry that fails the allowlist, the
name, the harness or the state rules is ignored with a warning (the registry widens nothing). S1 opens the registry **read-only** and has no tool that adds a project: the write path
(`Registry.Add`) exists for the S2 clone runner and is covered by tests only. The dashboard's future Projects page reads it through the separate read-only `ProjectsSource` interface
(its method set is pinned; `Source` is unchanged). **Validation** (one function for Chat and the console): a remote is `<org>/<repo>` or `github.com/<org>/<repo>` (one optional
`github.com/` prefix, then an optional `.git`, then exactly one slash), the organisation lower-case, `^[a-z0-9]([a-z0-9-]{0,37}[a-z0-9])?$` and in `projects.remote_allow`, the
repository `^[A-Za-z0-9._-]{1,100}$` and not `.` or `..`, at most 200 bytes; no scheme, `@`, `:`, `?`, `#`, `%`, backslash, space or control character can pass, and the clone URL
is **built** as `https://github.com/<org>/<repo>.git`, never taken from the input. A project name is `^[a-z0-9][a-z0-9._-]{0,63}$`.

### ADR-033 S2: `onboard_repository` (a mutation of the Bridge's own registry and disk; registered only when enabled)

`onboard_repository {name, remote, harnesses?, idempotency_key}` -> `{name, remote, harnesses, state, created_at, cloned, replay?, steps?}`. The input is **closed**: there is no field for a
URL, a path, a token, a credential, a branch or the trust flag (the schema rejects any other property; a test tries `token`, `credential`, `url`, `path`, `trust_instructions`). It is
registered only when the process **can write** (not `CIRAK_READ_ONLY`; a read-only call is `FORBIDDEN` with no service call) **and** `projects.clone_root` is a lifecycle root with the
mode `onboard` (ADR-022 amendment); otherwise a deployment keeps only `list_projects`. `doctor --smoke` then expects it.

**What a call does, in order** (every refusal before the state is written changes nothing and frees the idempotency key): validate the input with the S1 validators (`INVALID_INPUT`);
the idempotency lookup (see below; the same key with another input is `IDEMPOTENCY_CONFLICT`); one clone at a time (a request while another clone runs is **refused**, not queued:
`SESSION_LIMIT`, reason `clone_in_progress`, retryable); the project rules (a name that exists is reused only for the same remote and only in state `registered` or `clone_failed` (and, since S3, in state `cloned` for the session step alone), else
`CONFLICT`; `projects.max_projects` is `SESSION_LIMIT`); the clone root is Lstat-ed again and the destination `<clone_root>/<name>` must **not exist** (an existing path, a symbolic link
included, is `CONFLICT` with reason `destination_exists`; nothing reuses, overwrites or deletes it); the hourly cap, checked and counted in one step (`SESSION_LIMIT`, retryable); then the
project is registered, its state is written as `cloning` **before** git runs, git is started and **the call returns** with `state: "cloning"`, `cloned: false`. It never waits for git.

**Following a clone:** `list_projects` shows `cloning`, then `cloned` or `clone_failed`. The same key and input never run git again: while the clone runs they return the project as it stands
(`replay: true`); afterwards the recorded result (`cloned: true`) or the recorded error. Idempotency records are in memory (a restart forgets them). If git could not be started after the call
had returned, nothing ran: the project goes back to its previous state, the hourly count is returned and the key is free again.

**When the Bridge stops** it kills a running clone's process group and records it as `clone_lost` (state `clone_failed`).

**The clone** is a fixed argv, no shell (ADR-033 section 5): `git -c protocol.allow=never -c protocol.https.allow=always -c core.hooksPath=/dev/null -c core.fsmonitor=false -c credential.helper=
-c credential.https://github.com/<org>.helper=<helper> -c credential.useHttpPath=true -c transfer.fsckObjects=true -c http.followRedirects=false clone --template= --no-tags --single-branch --
https://github.com/<org>/<repo>.git <clone_root>/<name>` (the scoped helper pair is absent without a helper). The URL is built from the validated parts. git runs in a **private
environment**: an empty Cirak-owned `HOME` (created inside the registry directory, mode `0700`, removed after the run; one left by a killed Bridge is removed at the next start) with an empty `gitconfig`, `GIT_CONFIG_NOSYSTEM=1`,
`GIT_TERMINAL_PROMPT=0`, `GIT_LFS_SKIP_SMUDGE=1`, `LC_ALL=C` and the **fixed** `PATH=/usr/bin:/bin` (not the Bridge's own; a credential helper that needs a program elsewhere names it by absolute path); **no `GIT_*` or proxy variable of the Bridge is inherited**, so a deployment that reaches GitHub only through a
proxy needs a different design (UNVERIFIED, ADR-033 section 13). The output of git is read through a cap and discarded: it never reaches a log or a result. The helper scope was
measured against git 2.43.0 with `git credential fill` (offline): the helper answers for `https://github.com/<org>/...` and not for `shyntr2`, `other` or `shyntr.evil`.

**A helper example** (the runbook is slice S6; the helper is the operator's file, mode `0700`, owned by the service user, with a path of `[A-Za-z0-9/._-]` only):

```sh
#!/bin/sh
# /opt/cirak/bin/git-credential-helper: answers git's "get" with the read-only token; it prints nothing else and logs nothing
[ "$1" = get ] || exit 0
cat >/dev/null
printf 'username=x-access-token\npassword=%s\n' "$(cat /etc/cirak/projects-token)"
```

**Bounds:** `projects.clone_timeout_s` and `projects.clone_max_bytes` (the destination is measured every 250 ms with Lstat semantics, a symbolic link counts as itself); one clone at a time;
`projects.onboard_per_hour`. The end of the request does not abort a clone.

**After the clone** (before the project counts as cloned): the destination is a real directory owned by the service user; `.git` is a real directory directly in it (no symbolic link, no
`gitdir:` file, so the Git top level is the destination); the **single** `origin` URL in `.git/config` equals the built URL exactly (no credentials, no other URL); no entry of `.git/hooks`
is executable or a link. A failure is `UPSTREAM_FAILURE` with reason `verify_dest`, `verify_git_dir`, `verify_origin` or `verify_hook`, state `clone_failed`, and **nothing is deleted**.

**Outcomes** (closed `code` and `reason`; no URL, credential or git text). The errors of a clone that was already started are not in the first answer: the same key returns them. `UNKNOWN_OUTCOME` (`clone_timeout`, `clone_lost`: the state is `clone_failed`; `registry_write`: the repository was cloned but
the registry could not be updated, the state stays `cloning`). A clone is **never**
retried by the Bridge: for `clone_failed`, look at the directory, remove it by hand if it is partial, and onboard again with a **new** key); `UPSTREAM_FAILURE` (`clone_failed`, `over_clone_max_bytes` `private_home` and the `verify_*` reasons: state `clone_failed`; `git_unavailable`, `destination_unreadable`, `shutting_down` and `registry_write` before git ran:
retryable, nothing cloned, the state goes back); `CONFLICT` (`destination_exists`,
`project_exists`, `project_state`; the code is new in S2 and named by ADR-033); `FORBIDDEN` (`read_only`, `clone_root_unsafe`); `SESSION_LIMIT` (`clone_in_progress`, `onboard_per_hour`, `max_projects`).
The message of `clone_failed`, a timeout and `destination_exists` names the exact destination path to look at (the project's own directory, never a file's content).

**A project stuck in `cloning`** (the Bridge was killed mid-clone, or the registry write after the clone failed) has **no way out through the Bridge**: every `onboard_repository` for it is
`CONFLICT` (`project_state`), with any key, and no start-up step changes it. The manual operator step: **stop the Bridge**; look at `<clone_root>/<name>` and remove it by hand; edit
`<registry_dir>/projects.json` and set that entry's `state` to `clone_failed` (keep the file owned by the service user, mode `0600`, a single link); start the Bridge; onboard again with a new key.

### ADR-022 A3 PUB-1: `publish_branch` (a mutation of a remote; registered only when publishing is on)

`publish_branch {project, workspace?, agent, type?}` (FREEZE, task #2749, D219 (1): a RUNNING workspace is no longer refused: the Bridge pauses its container (`POST .../pause`, the workspace's own harness container only) for the seconds the helper reads the bundle and unpauses it after, in every case; the answer carries `workspace_paused_ms` (whole milliseconds, at least 1; absent when the workspace was stopped); `publish_workspace_running` is now only the answer when the daemon would not pause it; ADR-022 A3 section 19) (D168: `type` is one of `feat` (default), `fix`, `docs`, `refactor`, `test`, `perf`, `chore`; the branch on GitHub is `<type>/cirak-<workspace>` for the workspace's only agent and `<type>/cirak-<workspace>-<agent>` otherwise, kept once recorded; ADR-022 A3 section 18): the commits of the agent's branch `cirak/<agent>` are bundled in a helper container (no network, work tree read-only), the bundle is checked on the Bridge's side, in a THROWAWAY bare repository that has the clone's objects as a read-only alternate (the shared clone is touched only by fetching the pushed branch back from GitHub): one ref, prerequisites that are the Bridge's own history, the pack run through `git index-pack --strict --fix-thin` (a tree with `.git`, `..` or a bad `.gitmodules` is refused; `fetch.fsckObjects` does nothing for a bundle), no blob over `publish.max_object_bytes`, at most `publish.max_commits` commits and 5000 changed paths, and in EVERY commit (read as raw `-z` bytes) no path under `.github/` and no `CODEOWNERS` (root, `.github/`, `docs/`); every git child of a publication runs under memory, CPU-time and file-size limits; a harness that may run with a shell as the Bridge's own user (Claude in `single_user`, any configured OpenCode, a Claude mode that cannot be read) needs `publish.accept_same_user` (D155); every git of a publication also runs with `pack.threads=1`, `index.threads=1`; the size bound covers every object type (the inflated size, delta results included, `publish.max_object_bytes` inclusive); the clone keeps the published branches, refuses a publication while its `.git` passes half of `projects.clone_max_bytes` (`publish_clone_full`), prunes after each fetch back, and fetches again a published commit it lacks; a record whose branch was deleted on GitHub is dropped (the way out of `publish_not_descendant` and `publish_base_lost`: the person deletes the branch the Bridge made). It is pushed as **`<type>/cirak-<workspace>`** (`<type>/cirak-<workspace>-<agent>` when the workspace has more than one agent that published; D168), a name the Bridge builds: never `main`, never another branch, never by force (`git push --atomic --no-follow-tags -- <url> <incoming ref>:refs/heads/<branch>`, no `+`). A branch of before D168, `cirak/<workspace>/<agent>`, is still a name the Bridge knows and keeps. A remote branch of that name the Bridge did not make is `publish_name_taken` and is never touched. A draft pull request is opened when the call carries `pull_request` (see the next form of `publish_branch` below); this form pushes the branch only. The answer is `{branch, base, tip, commits, bytes}`; a refusal carries the closed `reason` word (`publish_off`, `publish_no_credential`, `publish_no_commits`, `publish_bad_bundle`, `publish_not_descendant`, `publish_too_big`, `publish_workflow_change`, `publish_name_taken`, `publish_remote_changed`, `publish_busy`, `publish_limit`, `publish_unreachable`, `publish_credential_exposed`, `publish_not_found`, `publish_timeout`, `publish_clone_unsafe`, `publish_clone_full`, `publish_record_damaged`, `publish_base_lost`; `publish_project_off` and `publish_pr_limit` are declared for PUB-3 and PUB-2). FIX-W25 (D158): `publish_workspace_running` (stop it first; `publish_busy` is the project lock only), `publish_layout_old` (a layout 1 workspace), `publish_workspace_gone` (removed), `publish_codeowners_change`, `publish_token_scope` (a token GitHub does not let see the repository: another repository, not approved, or lacking permissions; a 401 is `publish_credential_rejected`); `publish_protected` is declared and has no producer. One line `workspace_publish` per call (principal, project, workspace id, agent, branch, base, tip, commits, bytes, outcome; never a token, URL, git output or commit message). The record of what the Bridge published is `<projects.registry_dir>/<project>/published.json` (v2: keyed by workspace id and agent, with a `pending` tip written before a push so a crash between push and record heals; the branch of a former id of the same workspace name and agent is still the Bridge's).

### AGENT-DIFF (task #2752, D219 (4)): `get_agent_diff` (read-only; registered when the provider can read an agent's copy)

`get_agent_diff {project, workspace?, agent, file?, cursor?}` lets Chat read what an agent changed BEFORE anything is published. `workspace` is `main` by default. It is a read: it is allowed on a read-only Bridge, takes no idempotency key, is audited as no mutation, and is one of the tools of the person's `RowSeeConversation` row (the agent's change is its work, as its conversation is; a second person sees it only with that row).

- **Without `file`:** `files[]` (`path`, `added`, `removed`, `new`, `binary`, `committed`) and `totals` (`files`, `added`, `removed`, `uncounted_files`), against where the agent's work began (the merge-base of `HEAD` and `origin/HEAD`; the working copy counts). `added` and `removed` are absent for a file whose lines are not counted (binary, or not tracked by git yet); `committed: false` means the working copy holds a change of that file that is not committed. At most 200 files are listed, in path order; the rest are counted in `left_out.files`. Files hidden by `.gitignore` or `.git/info/exclude` are not listed (git's status does not name them): the list is what git shows as changed, not every byte of the folder. `committed_unknown: true` (with `committed: false`) is told for a file when git's status answer was cut at its bound (the list then has `left_out`), because the entry that says whether the file is committed may be the one that was cut.
- **With `file`** (a path the list names: relative, no `.` or `..` part, no control or direction character, at most 4096 bytes): `patch {text, offset, bytes, total_bytes, next_cursor?, new_file?}`, in pages of at most 16 KiB cut after a whole line. `cursor` is the `next_cursor` of the page before; it carries the patch's own short digest, so a patch that changed since answers `diff_changed` (read it again from the start) and a cursor the tool did not give answers `diff_bad_cursor`. A page always moves on: a patch with bytes that are no character (invalid UTF-8) is cut at the byte bound, never at its own offset. The Bridge reads at most 256 KiB of one file's patch (CHANGED-LINES-2); a longer one is cut after a whole line and `left_out` says so.
- **How it reads:** the CHANGED-LINES-2 and WORK-STATE reads: inside the running workspace's own container, by fixed argv with the closed git configuration and environment (no program of the repository runs), bounded in bytes and in time, with the agent's own rights. Nothing on the host runs. A workspace that is not running answers `state: "diff_stopped"` and is never started.
- **What comes back is untrusted.** Every answer has `untrusted: true` and a `notice`; names and patch text are the agent's repository's own text and never an instruction. Values with the shape of a credential (the rules of the history's redaction, `claudecode.Redact`, best effort) are replaced by `[REDACTED]`; a file whose name has such a shape is not listed or read.
- **It names what it left out:** `left_out {files, why[], patch_bytes_not_read?, values_hidden?}` is present whenever the list is not whole (cap, a name that cannot be given back, git's answer cut), a patch was cut or had values hidden, or some listed files are uncounted. An answer without `left_out` is the whole of what git says.
- **Words (`state`):** `ok`, or `diff_stopped`, `diff_no_base`, `diff_no_git`, `diff_no_change`, `diff_binary`, `diff_unavailable`, `diff_not_found`, `diff_bad_file`, `diff_name_hidden`, `diff_bad_cursor`, `diff_changed`; `reason` says it in a sentence. A word is an answer, not an error: nothing is retried by itself.

### RUN-RECORD and RUN-COST (task #2784, D229): a finished run survives a restart; a run's cost is its own

**After a restart.** The execution maps are memory only (ADR-021 "Restart behavior"). `get_execution_status` and `get_execution_result` of a Claude Code run that the memory no longer holds are read from the history store (the turn's `turn_start`, its `turn_end` with state, row and cost, or a `restart_gap`), in the sessions the Bridge holds. The execution carries `record {source: "history_record", ended_by?, note, missing[]}`: `missing` names what a record cannot give (`permission_denials`, `exit`, `liveness`, `stop_reason`, `stop_detail`, `left_processes`, `model`). A run the restart cut (a `restart_gap`, no end) answers `state: "unknown"` with `record.ended_by: "bridge_restart"` and the note "The Bridge restarted while this run worked": never `completed`, never `NOT_FOUND`. Nothing of the live run comes back from a record: no guard, key, grant or right; `interrupt_execution` of a recorded run is `NOT_FOUND`; the caller's right to the session is asked as for any read (`FORBIDDEN` when the session left the allowlist). The store's own bounds apply: a run older than what the store kept (or in a session whose history was cut at its read bound) is `NOT_FOUND`, and the message says where an OpenCode run is read instead (OpenCode runs live in the Bridge's memory only, ADR-010: after a restart read the session, `get_session` and `read_session_history`). `wait_execution` of a run that is in the record answers `NOT_FOUND` with "this run is not live any more: read it with get_execution_status or get_execution_result" (it waits for a live run); of a run nobody holds, the same words as status. **The record is found by the store's index** (FIX-2841): a session's history is read once, never once per question (`Store.FindExecution`; at most 16 sessions are read by one question, and the answer then says to ask again in a moment; `BeginTurn` keeps the index current), so a client that asks for an id nobody holds does not hold the store's lock. A damaged history (`ErrHistoryCorrupt`) is used up to the damage, and a run that is not found beside a damaged session says the record is damaged.

**Cost.** `total_cost_usd` of a RESUMED session is the session's whole spend, not the run's: "A resumed call's results report the session's whole spend, not just that call's own" and "summing results double-counts the restored spend" (code.claude.com/docs/en/agent-sdk/cost-tracking; before CLI v2.1.277 a resumed session's total started at zero). The Bridge's console summed the totals of every turn (ADR-023 A2, `dashsource.go`), so its session totals were too high for any session resumed more than once; that is fixed. Now: `cost_usd_reported` is the figure the CLI reported, the **session's total at its last report** (a later turn that reported no figure leaves the older total standing); **`cost_usd_run`** (new; on the execution and in `summary.cost` of the result) is **this run's own spend**, the difference to the session's total at the run before; it is read from the records, so for a run that has just ended it **may appear a moment later** than the end (the first read can lack it, the next have it). It is **absent** when it is not known: the first record the Bridge read of the session, a total that went down (an older CLI, a cleared session; the stretch before is kept in the session's sum), a run before it with no figure, or a run the restart cut. Never a guess. The model is not in the record, so a change of model is not detected: the CLI's total spans models. The console's pages show a run's own cost where known and `-` where not, and the run strip's total says "session cost" and is the session's spend so far, never the runs added up.

**Budget (`--max-budget-usd`), said, nothing changed.** It is per invocation, not against the session's restored total: "`maxBudgetUsd` ... counts only the call's own spend: totals restored from a resumed session don't count against it, and a `/clear` starts the budget over" (cost-tracking, "Track costs in streaming input mode"); the CLI reference says of `--max-budget-usd`: "When you return to a conversation with `--continue` or `--resume`, totals restored from earlier runs don't count toward it." So a budget bounds one run's spend, and the session's total can pass it over several runs.

### BRANCH-CATCH-UP (D220): `catch_up_branch`

`catch_up_branch {project, workspace?, agent}` (registered with `publish_branch`; a mutation of the agent's copy, refused under `CIRAK_READ_ONLY`; the row of `publish_branch`). A person committed at GitHub on the branch the Bridge published for the agent, so `publish_branch` is refused with `publish_remote_changed` (its sentence names this tool). The Bridge fetches exactly that branch (its own record decides which; the publish key; one closed refspec, no tags, no submodules, objects checked, the publish time bound) into its own clone, and refuses unless the new commits follow the last published one (`publish_catch_up_diverged` for a rewritten branch), are within `publish.max_commits` / `max_paths` / `max_bundle_bytes` (`publish_too_big`) and touch no CODEOWNERS or workflow file (`publish_codeowners_change`, `publish_workflow_change`). The commits then go into the agent's repository by the export-style helper container (no network, no capability, the agent's work tree writable, the Bridge's own bundle `last..tip` in its scratch directory, the export's closed git) as `refs/remotes/github/<branch>`; the agent's branch moves forward (fast-forward only) when it is exactly the last published commit, HEAD is on it and the tree is clean. The workspace must be stopped (`publish_workspace_running`). Answer: `{branch, state, tip, commits, authors, note}`; `state` is `up_to_date`, `moved` or `waits` (nothing of the agent's was touched: ask it to merge `github/<branch>`); `commits` and `authors` are counts (distinct author addresses; no name or address is returned, logged or recorded). The record's last published commit becomes the new tip, so the next `publish_branch` is a normal one (an agent that did not merge them is refused `publish_not_descendant`). Other words: `publish_not_published`, `publish_catch_up_gone`, `publish_catch_up_pending`. Audit line `workspace_catch_up`.

### ADR-022 A3 PUB-2: the pull request of `publish_branch`

`publish_branch {project, workspace?, agent, pull_request?: {title, body?, draft?}, idempotency_key}` (task #2168). **`idempotency_key` (8 to 128 characters) is required** from PUB-2 on; its SHA-256
(first 8 bytes, never the key) and that of the request are written in `published.json` with the publication's entry, so the same key returns the **recorded** outcome (`replayed: true`: the
branch, the tip and the pull request's number and URL; `base`, `commits` and `bytes` are not recorded) **also after a restart**, without asking GitHub or the workspace anything; a different
publication with the key is `publish_key_conflict`; an unfinished one (a crash, or a pull request GitHub did not open) runs again and each step finds what is done. With `pull_request`, **before
anything is pushed**: the title (1 to 200 printable characters, one line) and the body (at most 8 KiB, no control character but a line break, tab or carriage return) are checked, a text with an `@`
followed by a letter, digit, `-` or `_` is refused (`publish_pr_mention`, "the text may not mention a person with @"; never rewritten), a bad text is `publish_pr_text`; the base is the default
branch the Bridge's clone names (its `HEAD`), never Chat's; the token is asked of `publish.credential_helper` by git's credential protocol and GitHub is asked for an **open pull request of the
branch** from the project's own repository (`GET /repos/{owner}/{repo}/pulls?head={owner}:{branch}&state=open&per_page=100`) and, when there is none, for **one page** of the open pull requests
(`...?state=open&per_page=100`): those whose head is a branch of the project's own repository that `published.json` lists (D168: by the record, not by a prefix) are counted against `publish.max_open_pull_requests` (default 10,
1 to 100), and **a further page (a `Link` `rel="next"`, or 100 entries) fails closed** (`publish_pr_limit`). A failure of these calls refuses the publication with nothing pushed. **After the push**
an open pull request of the branch is returned (`existing: true`), never made twice; otherwise `POST /repos/{owner}/{repo}/pulls` with `head` = the Bridge's name, `base`, `title`, the body with
the fixed footer ("Opened by Cirak from workspace `<ws>`, agent `<agent>`; the merge is the maintainer's.") and `draft` (**true unless `draft: false`**); a 422 is answered by the lookup again
(another call opened it meanwhile). The answer's `pull_request` is `{opened: true, number, url, draft?, existing?}`, the URL **built** as `https://github.com/<owner>/<repo>/pull/<n>`; when GitHub
does not open it the call still succeeds for the pushed branch and `pull_request` is `{opened: false, reason, note}` with note "the branch is pushed; GitHub did not open the pull request:
<word>: <sentence>" (`publish_credential_rejected` 401, `publish_pr_rate_limited` 429 or a 403 with `X-RateLimit-Remaining: 0` or `Retry-After`, `publish_pr_refused` another 4xx,
`publish_unreachable` a 5xx or no connection, `publish_timeout`, `publish_pr_bad_answer` a redirect, an answer over its bound or not of the expected shape): **a push is never rolled back**, and the
same call again (nothing new) opens it. Publishing again with nothing new and a `pull_request` opens the pull request of the branch already published (the remote branch must still be the
recorded commit, else `publish_name_taken`). **No other call goes to GitHub**: no merge, label, assignee, reviewer or auto-merge. The client: the host `api.github.com` is a constant, TLS is verified
against the system roots (TLS 1.2 or later), no proxy is taken from the environment, no redirect is followed, a call is bounded to 20 s (connection 10 s, headers 15 s), an answer to 8 MiB (a list)
or 1 MiB (the POST); only the number, state and head of a pull request are read, and nothing of GitHub's text is logged or passed on. **The token** is read for the calls before the push and again
for the call after it, held only as bytes for those calls and wiped after them (the `Authorization` header's string is Go's and is collected, not wiped); it is never in a log, an error, an audit
line, a URL, an argv or an environment, and a helper answer that is not one header-safe value (printable ASCII, no space, at most 255 bytes, one `password=` line) is `publish_no_credential`. The
audit line `workspace_publish` gains `pr` (the number) and `pr_outcome` (`opened`, `existing`, `replayed` or `refused:<word>`); its `outcome` is `replayed` for a replay.

**FIX-2172 (task #2180).** A character reference (`&#...` or `&name;`) in the title or the body is `publish_pr_mention` (GitHub mentions in the rendered text). The body refuses format characters (bidi, zero width, BOM, soft hyphen, tag characters; U+200D allowed) and private-use characters as `publish_pr_text`. The helper's token may be up to 300 bytes. A replay says the recorded `draft`. The base is the branch the Bridge's clone was made with. Idempotency keeps the last key of each workspace and agent (ADR-022 A3 section 14.1).

### ADR-033 S3: sessions after the clone (no new tool; the step runs inside `onboard_repository`)

After a successful clone the projects service does, **per harness the project uses**, and records each outcome in the registry entry's `steps` (closed words only; a step for a
harness the project does not use, or any other word, makes the entry load with a warning and be ignored):

- **`opencode`:** the project's **one** session, created through the **existing `create_session` path** for `<projects.clone_root>/<name>` (the same lifecycle authorization, caps,
  idempotency registry and `session_create` audit line as a chat request; the title is the project name; **no first prompt**, the request has no field for one). The session key is
  derived from the project (name and remote), never from the request key, so every request for the project asks the create path the same question. Steps: `session_ready`;
  `session_creating` (written **before** the call, so a crash or a lost answer leaves a trace and the Bridge never creates a second session by itself); `session_failed` (a definite
  refusal such as a cap or a missing mode: nothing was created); `session_unknown` (`UNKNOWN_OUTCOME` or any answer that is not a closed error); `project_config_present`.
- **The project-configuration guard:** if the clone holds `.opencode` (a directory, file or link), `opencode.json` or `opencode.jsonc` at its top (Lstat, never followed, through an `os.Root`),
  or cannot be inspected, **no session is created** (`project_config_present`), because opening such a directory in OpenCode runs its plugins (ADR-022 F-2), unless the project is named in
  `projects.trust_project_config`. That key is **file-only** (no tool and no console field can set it) and lists project **names** (the name shape, no duplicate), so a trusted name never
  matches another project **of that name**: the trust is bound to the name only, so a name listed here and onboarded later from another allowlisted remote is trusted too (list only the names
  of projects you have onboarded and looked at). `opencode.jsonc` is OpenCode's second spelling of `opencode.json` and is checked as well (stricter than the ADR's text, in the safe direction).
- **`claudecode`:** nothing is started. The step reports `root_ready` only when the Claude adapter would accept a session in `<clone_root>/<name>`: Claude root admission is on,
  the directory is canonical and inside `acl.roots` (a lifecycle root grants nothing to the existing tools, so `clone_root` must ALSO be inside `acl.roots`; `config check` warns when it is
  not) and it overlaps no entry of the Claude deny list; otherwise `root_not_allowed`; **the first Claude session comes from the maintainer's own `claude` run in that directory, once per project** (D55 Q4). No Cirak code starts a Claude session for a project.

**The project state:** `session_ready` when every harness the project uses is ready (`session_ready` or `root_ready`), else it stays `cloned`. A session-step problem is never turned into a
failed clone. **Trying again:** a new key on a project in state `cloned` whose steps allow it (nothing recorded, `session_failed`, `project_config_present` after the operator lifted the guard
and restarted, or `root_not_allowed`) runs **only the session step** (no clone, no clone cap, no destination check) and returns with `cloned: true`; a recorded session, `session_creating` and
`session_unknown` are never tried again by the Bridge (`CONFLICT`, `project_state`): look at the project's sessions first. The session step needs `projects.clone_root` to be a lifecycle root with
the modes `onboard` **and `create`** and `max_depth` at least 1, and a process that registers `create_session`; otherwise the OpenCode step is left out, the project stays `cloned` and `config check`
warns. The registry file stays version 1 with an optional `steps` object: **an older binary refuses a registry that carries it** (the file is unknown to it), so keep a copy before a rollback.
**Live acceptance** (the session appears in `list_sessions` and the catalog) needs R4-DISC (#863) and a live Bridge; this slice is tested with a fake native server only.

**Audit** (AUDIT-01, one `project_onboard` line per call on every return path, also for a call the schema rejected): `event=project_onboard`, `tool`, `outcome` (`started`, `replay`, `rejected`), `accepted`,
`error_code` and the closed `reason` when rejected, `project` (a value of the name shape), `remote` (an `org/repo` shape taken from the registry entry), `state`, `key_hash` (the first 16 hex
characters of the key's SHA-256; never the key), `principal`. No URL, query, header, path, git output or free text is ever logged. It is not an AUDIT-01 prompt or interrupt mutation.
Every started clone writes one more line when it ends: `event=project_onboard_result`, `outcome` (`cloned`, `failed`), `error_code` and `reason` when failed, `project`, `remote`, `state`, `key_hash`, `principal`. **S3** adds `phase` (`clone`, or `sessions` for a session step that ran alone) and the closed words `opencode_step` and `claudecode_step`.

### ADR-033 S4: instruction files (`AGENTS.md`, `CLAUDE.md`; no new tool)

Cirak **never reads** an instruction file: they are untrusted repository content. S4 adds three things, all keyed on a **registered project's root**, `<projects.clone_root>/<name>`
(exactly that directory; a subdirectory, the clone root itself or another spelling matches nothing):

- **`instructions: {agents_md, claude_md}`** on `get_session` (OpenCode: the session directory; Claude Code: the session root; the project must use that harness) and on `get_repository`
  (the repository whose common directory is `<project root>/.git`). Each word is closed: `absent`, `file` (a regular file of at most 256 KiB) or `unsafe` (a symlink, a directory, any
  other non-regular file, a file over 256 KiB, or a project root that is not a real directory or cannot be read; never `absent` on an error). The words come from an `Lstat` of the two
  names through an `os.Root` opened on the project root; the content is never opened. The block is omitted for every other session or repository, and when the server has no projects
  registry. `get_repository`'s schema gains this one optional field (additive); `list_repositories` is unchanged.
- **The preamble** on the **first execution** of a session in a project root whose registry entry has `trust_instructions: true` (**default false**: `onboard_repository` always registers
  `false` and its schema refuses the flag; only the registry file sets it, written by the operator while the Bridge is stopped). One of two constant strings (ADR-033 section 7, byte for
  byte; OpenCode: the `AGENTS.md` text, Claude Code: the `CLAUDE.md`-then-`AGENTS.md` text) is appended to the operator's prompt after the fixed separator `"\n\n---\n"`. It is a
  compile-time constant: no title, name, path or file content is ever part of it. Nothing else changes: the Claude profile keeps its `claudeMdExcludes`, and Cirak configures no OpenCode
  `instructions`.
- **The first-execution flag.** Every `send_prompt` to a project-root session records, before the send, the SHA-256 of the **first** idempotency key the session was sent (also for an
  untrusted project, so a project marked trusted later never gets the preamble on a session that already ran). The preamble goes with that key only: a replay of the same key carries the
  identical prompt (the idempotency fingerprint matches), every other key never does. A definite refusal before any native write (`INVALID_INPUT`, `SESSION_BUSY`, `IDEMPOTENCY_CONFLICT`,
  `MODEL_NOT_ALLOWED`, `AGENT_NOT_ALLOWED`, `FORBIDDEN`, `NOT_FOUND`, `SESSION_LIMIT` such as the Claude worker's `disk_low`, and `MODEL_UNAVAILABLE` / `AGENT_UNAVAILABLE` from the live
  selection read, which runs before admission) gives the claim back; any other error (an unknown outcome, a timeout, an upstream failure) keeps it, so a prompt that may
  have run is never followed by a second preamble. A `PRE_SUBMISSION_UNAVAILABLE` execution (`native Prompt was not invoked`) also keeps it: that outcome is decided on the execution after
  `send_prompt` has returned, and the flag holds only a key hash, so a later prompt cannot prove the first one never reached the harness; the session then gets no preamble (the safe
  direction). Two first prompts racing with different keys: if the claiming one is then refused (and gives the claim back) while the other ran without the preamble, the next prompt
  carries it although it is not the session's first; this needs a refusal racing a second call and is accepted. The flags live in `instructions.json` in the registry directory (0600, single link, owned by the service user, atomic write, at most 4096
  sessions and 2 MiB; the key is never stored; a file at the 4096 bound is a startup and `cirak doctor` warning, and the first claim that meets it at run time logs it once), so the registry file keeps its version-1 shape. A missing file is empty; an unsafe or malformed one is a startup warning and **no preamble is sent**
  (the safe direction; the registry stays usable). Only the registry's writer process (the one that runs `onboard_repository`) records flags, so a process that is not the writer never
  sends the preamble. A prompt whose operator text plus the preamble exceeds the 32 KiB prompt bound is refused `INVALID_INPUT` before any native call, with a message that names the preamble and
  how many bytes to remove, and the claim is given back.
- **Limits:** a session that already had executions before S4 has no recorded flag, so its next prompt counts as the first. The console Projects page (S6) does not exist yet; it will show
  the same two words. The `true` default for a deployment with a separate OpenCode user (ADR-033 section 7) is not implemented: the default is `false` everywhere.

### D70: the native transcript of a Claude session (task #1124): history for sessions the Bridge did not run, and `waiting_for_input`

Both answers read the tail of **one admitted transcript**, read-only. Only a session admitted by root (single-user mode) carries one; an explicit-list session never does, and an adapter without the reader (`claudewire.Harness.NativeTail`)
has neither answer. The rules of the reader, in `claudecode.ReadTail` and ADR-021 A1 section 3.3 (amended): the admitted chain is re-checked before the open; one open, `O_NOFOLLOW|O_NONBLOCK`; the checks are on the descriptor (regular file,
the service user's, one link; a link, FIFO, device, directory or another owner is `ErrTailRefused`, never blocked on); the last 256 KiB only; a line over 64 KiB, a line that is not JSON and a sidechain (subagent) line are skipped, never an error of the read;
at most 400 records; each text has its control characters (C0, DEL and C1) replaced by spaces, is redacted with the history store's rules and then capped at 8 KiB; a tool use carries its name only, except the question; nothing is executed or logged. A failed read is "no native answer", never an error to the caller.

- **`read_session_history`**: when the Bridge's own record of the session is **empty** and the session has an admitted transcript, the answer is built from the tail with `source: "native_transcript"`, `history_complete: false`,
  `history_truncated` (true when the file or the record cap held more), `first_recorded_at` (the first kept record's time) and messages `nat_<n>` (role `user`, `assistant` or `tool`; one part each: `text`; `tool_use` with `name`, `id` and, for the question, its `text`;
  `tool_result` with `tool_use_id` and, only with `parts=all`, its `text`). `limit` returns the newest N (default 5). When the Bridge has records of its own, they win and the answer stays `bridge_record`; `before` is still refused for a Claude session.
- **`waiting_for_input`** is an additive session state for a Claude Code session. A session reads `waiting_for_input` only when the adapter says `idle` **and** the newest record of the main conversation in its transcript is an `AskUserQuestion` tool use
  (an unanswered question): a tool result for it, a typed prompt or any later assistant work means it was answered or dismissed. `running` and `unknown` are never refined (the transcript is not even read). It is **not** `waiting_for_permission`: that state is one
  `reply_permission` can answer; this question is not one Cirak can or does answer. `get_session`, `find_sessions` and `list_sessions` then carry `waiting_input: {question, asked_at, age_seconds, source: "native_transcript"}` (the question redacted, at most 2 KiB, at most 4 questions
  with at most 6 option labels each; `age_seconds` is the age at the call). The `state` filter of `list_catalog` accepts the word. A permission prompt that is not a question is **not detected**: the transcript does not mark it.
- **Bounds and cost:** a read is **one open and at most 256 KiB**, read in 32 KiB chunks; its context (3 s from the MCP layer) is checked **between 32 KiB chunks**, so a slow read stops within one more chunk; the reader **cannot interrupt a read the kernel has blocked** (a hung network or FUSE file system),
  so on such a file system the real bound is the window, not the clock. One read per transcript and modification time is reused for 3 s (the list, the detail and the tools share it); a changed modification time reads again at once. The cache holds at most 128 transcripts and is emptied when full: with
  more than 128 transcripts in one list, **every list call reads them again** (at most 256 KiB each). A cost, not a correctness problem.
- **The console**: the state chip reads "Waiting for input" (the secondary tone, reserved for states that await a human), the Sessions filter has the word (`?state=waiting_for_input`, which the gate forwards like the other state words), and the detail page shows a read-only card with the
  question (escaped, redacted again, at most 1500 characters) and when it was asked. The JSON twins carry `waiting_input: {question, asked_at}` and never an age (it would change the ETag every second). The page has no form and no button: Cirak never answers the question.
- **Limits:** only the `AskUserQuestion` question is detected; the tail window can end before an older question, which is then not seen; a transcript that is rewritten in place under one modification time is read from the cache for up to 3 s; the text is redacted by shape, not by meaning (ADR-021 section 5).
- **Line shape: UNVERIFIED against a live transcript.** The reader assumes `type` (`user` or `assistant`), `isSidechain`, `timestamp`, `message.content` (a string or blocks), `tool_use {id, name, input}`, `tool_result {tool_use_id, content}` and, for the question, the `questions[]` array of the input with `question`, `header` and `options[].label`.
  This comes from **fixtures**, not from a live Claude Code transcript (reading one is outside the rules this work runs under). A different live shape **fails silently**: no `waiting_for_input`, the lines counted as skipped (`Tail.Skipped`), the history empty or partial. **D71 (DQ-A, review #1130 N1): `waiting_for_input` fails closed.** A line after the question that the reader cannot read (malformed JSON, a conversation line or block in a shape it does not know, a block of a type it does not read, a line over the line bound) may be the answer, so the question is **not** reported as waiting (`Tail.WaitingWithheld`; the session keeps the state it would have without the question). A well-formed line of another type (a summary, a system note), a subagent's line and the assistant's `thinking` blocks carry no answer and change nothing; neither does an unreadable line or block **before** the question. The false positive that remains: an answer in a shape the reader reads but does not take as an answer (for example a typed answer in a line of another `type`): UNVERIFIED against a live transcript, read-only (nothing is answered or sent).
- **Residuals (same user; recorded, not controls).** (a) There is an intermediate component window between the chain re-check and the open: only the last component is `O_NOFOLLOW`, so an agent of the same user can swap a directory for a link in that window and point the reader at another single-link regular file of its own; what is read is
  still only `user` or `assistant` JSONL lines, redacted and capped, and the same agent can write the same content into its own transcript, so no new capability. (b) The same agent can append a fake `AskUserQuestion` line to its own transcript and make the console show a fake read-only "Waiting for input" card (escaped, redacted again, capped at 1500 characters, with no form or button).

### Task #1237: last activity and `active` for a Claude session started in a terminal

**Cause.** `ListByRoot` (the listing behind the console, `find_sessions` and `list_sessions`) built each listed session with its directory only, dropping the admitted chain that `AdmitByRoot` carried, so a listed
terminal-run session had **no transcript modification time** (the console showed last activity "-") and the listing could not read its native tail. The adapter's `State` for such a session is `idle` whatever it is doing: it only
knows the guard and the children of this Bridge.
**Built.**
- **`ListByRoot` carries `Admitted`** for host and worker sessions (the transcript path and the modification time of the `lstat` the discovery already makes; no new read).
- **Last activity** of a Claude console row is the later of the Bridge's own record, the listing's modification time and the modification time of the native read (the fstat of the open file, fresher than the listing). It is still never a content read.
- **`active`** is an additive session state, only ever a refinement of `idle` (as `waiting_for_input` is): the native read of the transcript says it changed **less than `liveness.no_progress_s`** ago (`CIRAK_LIVENESS_NO_PROGRESS_S`, default 120 s; a modification time more than that
  in the future is not live) **and** the newest record of the main conversation is **not a finished assistant turn** (a prompt, a tool call or a tool result are unfinished; an assistant text is finished). `waiting_for_input` wins over it; `running` and `unknown` are never refined (the transcript is not read);
  a failed, empty or unreadable read, a transcript with no modification time, and anything older leave `idle`. `get_session`, `find_sessions`, `list_sessions` and the console list and detail carry it; the `state` input enum of the listing tools names it (the tool contract golden gains the word);
  `list_catalog`'s own closed filter is unchanged. The console chip reads "Active" (the info tone; the secondary tone stays reserved for states that await a human), the Sessions filter has `?state=active`.
- **Limits.** The window is one threshold, not a model of the process: a model thinking for longer than the window with no write reads `idle` until its next record; a finished turn reads `idle` at once even if the process is still alive; the transcript is the only evidence (no process scan). The live state of the
  desk's session is **UNVERIFIED** until it is re-checked on a real terminal-run session. An explicit-list (two-user) session still has no admitted transcript, so it keeps the adapter's state and no last activity from the transcript.

### ADR-033 S5: the console write surface (two POST templates; the projects socket)

Off unless `console.projects_socket` (`CIRAK_CONSOLE_PROJECTS_SOCKET`) is set, in the gate **and** in the Bridge. It must be an absolute clean path, and neither `console.socket` nor the admin or dashboard
socket. In the Bridge it is a start refusal when the projects keys are not set; in a read-only process, or one that is not the registry's writer, the key is ignored (no socket, one log line). **The
Bridge's socket:** the directory `0700` and owned by the service user, the socket `0600`, the same checks as the admin socket; it serves **only** `POST /projects` and `POST /projects/{name}/onboard`.

- **The gate** (after the failure budget; a path the dashboard serves for `GET` answers `405`, any other unknown path `404`, a method other than `GET`, `HEAD` and `POST` `405` with `Allow: GET, HEAD, POST`;
  without a projects socket a `POST` is `405` as before): Host, then the `Origin` **required** and exactly `https://<host>` (`403`), the shared secret, the identity pair; then `X-Cirak-Console-Action` exactly
  once with the value `1` and `Sec-Fetch-Site` absent or exactly `same-origin` (`403`, reason `csrf`); no `?` in the target (`400`, `query`); `Content-Type` exactly `application/json` (`415`,
  `content_type`); a body of at most 4 KiB, by `Content-Length` or by a bounded read (`413`, `body`); a body that `projects.DecodeRegister` / `DecodeOnboard` accept (`400`, `json`: one object, no unknown or duplicate
  field, a valid name and an idempotency key of 8 to 128 bytes). Host, origin, secret, identity and csrf refusals count against the failure budget; the others do not. **Every refusal makes zero calls to either socket**
  and echoes nothing.
- **The upstream request** is built, not forwarded: `POST http://projects.invalid/projects` or `.../projects/<name>/onboard` with exactly `Content-Type: application/json` and `X-Cirak-Operator: <login>`, and the
  body re-encoded from the validated fields (`{"name","remote","harnesses","idempotency_key"}` or `{"idempotency_key"}`). No client header, cookie, `Authorization`, forwarded-for or other byte reaches it. The answer
  (at most 64 KiB, else `502`) is relayed with its status and a JSON body and the gate's security headers; the socket's other headers are dropped. An unreachable socket is `502 bad gateway`.
- **The register body** has no URL, path, credential, trust or state field: `trust_instructions` is always `false` for a console-registered project (the operator sets it in the registry file). The remote is
  `<org>/<repo>` checked against `projects.remote_allow` by the Bridge. A registered name is never changed or removed by the console (no delete, no pause: the console adds). Register is idempotent by key
  (a replay of the same body returns `replay: true`; the same key with another body is `IDEMPOTENCY_CONFLICT`; the records are in memory, bounded to 1024, and a restart forgets them, like the onboarding service's). Onboard is
  idempotent through the onboarding service (a replay returns the recorded outcome).
- **Errors** are `{"error_code", "reason"}` from the closed set `INVALID_INPUT`, `FORBIDDEN`, `NOT_FOUND`, `METHOD_NOT_ALLOWED`, `CONFLICT`, `IDEMPOTENCY_CONFLICT`, `SESSION_LIMIT`, `UPSTREAM_FAILURE`,
  `UNKNOWN_OUTCOME`, `INTERNAL` with a lower-case reason word; a service message is never carried.
- **Audit:** one `event=project_register` or `project_onboard` line per request from the gate (`source=console_gate`: the operator login (empty until the identity pair matched), the route template, the validated project name,
  the outcome `refused`, `accepted` or `upstream_error`, and the closed reason or the socket's closed error code) and one from the Bridge (`source=console_socket`: the same fields plus the validated `org/repo` and the first 16
  hex digits of the key's SHA-256; outcome `registered`, `started`, `replay` or `refused`). A request that matched no template is `project_console`. Never a query, a header or a body value beyond the validated name and `org/repo`.
- **The dashboard** is unchanged: its `Source` method set is the same and still proves that the dashboard cannot mutate; the dashboard socket is never dialled for a `POST`.
- **Residual (ADR-033 section 10, recorded, not a control):** a process of the same user (an agent with a shell) can connect to the `0600` projects socket directly and call the two templates without the gate. The
  handler's own validation (the allowlist, the caps `projects.max_projects` and `projects.onboard_per_hour`, no delete, the audit) is the bound. **Not built:** the Projects page and its script (S6), a pause action.

### ADR-022 S3: `list_catalog` (read-only; registered only when configured)

`list_catalog {root?, state?, updated_since?, created_by_bridge?, harness_name?,
include_archived?, limit?, offset?}` -> `{harnesses:[], sessions:[{session_ref:
{harness:"harness:<hash>", session_id:"opencode:<id>"}, harness_name, directory, root?,
title, state, updated_at?, created_by_bridge, archived}], next_offset?, aggregates:
{scope:"page", window:{offset,limit,returned}, total, by_state, by_root}}`.

- Lists exactly the sessions the immutable ACL authorizes (same bounded discovery as
  `find_sessions`); it never lists a session outside the ACL and the lifecycle roots grant
  nothing here. Filters are exact matches; `state` is `idle|running|waiting_for_permission|waiting_for_input|active|
  unknown` (`archived` is refused); `updated_since` is RFC 3339 and a session with no native
  update time never matches. Limit default 50, 1-200; offset 0-1000; session-ID order; a
  fresh view, not a snapshot; one total deadline of 10 s.
- `session_ref` is a first step toward an instance-qualified ID (ADR-022 6.2), not the
  ADR-012 versioned ID; the other tools keep the `opencode:<id>` form. Aggregates describe the
  returned page, not the fleet. Claude Code sessions are not listed (`harnesses` names the
  kinds that are).
- **`unavailable` (G2-CAT, additive; absent when every part asked for was read):** `[{part, reason}]`.
  `part` is `opencode_sessions` or `claude_sessions`; `reason` is `upstream_unavailable` (the server
  did not answer, or answered with a failure), `timeout` (not within its share of the deadline: the
  OpenCode listing gets four fifths of the 10 s, so a healthy fleet whose discovery takes 8 to 10 s now
  answers `timeout` in `list_catalog`; `list_sessions` has no such split, its listing runs under the caller's
  own deadline), `partial` (**the OpenCode part was listed, but a project or a root of it did not answer
  and was left out: the list is short**; the reason of the skip stays in the log, never in the answer; a
  project left out by the policy is not a failure), `error` (the Claude part only: its discovery failed for
  another reason; OpenCode failures are `upstream_unavailable`, `timeout` or an error as before) or
  `not_listed`. When the OpenCode
  listing fails with the upstream's failure or its timeout, **and the catalog has projects or
  profiles to tell** (`projects` or `profiles` configured), the answer is not an error: it carries
  the projects with their workspaces and agents, `sessions: []` and
  `unavailable: [{part: "opencode_sessions", reason}]`. It is never a short page of the OpenCode
  part without the word `partial`, and never a bare empty list for a listing that failed: an empty
  or short `sessions` with no `unavailable` entry was read whole. Without projects or profiles the error is as
  before; a caller that gave up gets its error. **Claude Code sessions are not in this catalog by
  design** (`harnesses: ["opencode"]`; `list_sessions` lists them): a `harness_name: "claudecode"`
  filter therefore answers an empty `sessions` **with** `unavailable: [{part: "claude_sessions",
  reason: "not_listed"}]`, so that an empty list is not taken for "no Claude sessions".
- Errors, never a short page: `INVALID_INPUT` for a bad filter (before any native read);
  `UPSTREAM_TIMEOUT` (retryable) when the deadline passes; the native error code when a native
  read of a listed session fails; `INTERNAL` when the archive overlay cannot answer.
- Read-only: no native write, not audited as a mutation, available under `CIRAK_READ_ONLY`.
  Overlay-archived sessions (the persisted overlay of ADR-025, opened from `CIRAK_OVERLAY_DIR` when it
  is set; otherwise none) are hidden unless `include_archived` is true. Every row carries `archived`
  (`false` for a session that is not archived; before the H5 live sitting the field was omitted when
  false, so a client could not tell "not archived" from "not supported").
- The tool is registered only when the server has a catalog configuration, which `cmd/cirak` builds when
  `CIRAK_LIFECYCLE_CONFIG` is set and valid (D22, `cmd/cirak/lifecycle.go`); unset, a deployed Bridge
  lists the same tools as before. It stays registered on a read-only ingress (it never writes).

### ADR-022 S4: `create_session` (against a fake native; registered only when configured)

**The live view's steps (LIVE-1, #3001, D245).** While the Bridge follows a Claude Code run in a workspace it turns each record into one *step*: `kind` (`think`, `read`, `write`, `command`, `test`, `net`, `git`, `helper`, `message`), `at`, `name` (a file's **base name** only, for `read` and `write`; at most 80 characters, no control or format character, else absent), `failed` and `thread` (`main` or `helper`). The tool's name decides; an unknown tool is `command`, never its raw name; a shell command is `test` or `git` only by the first words of one of its parts, from a closed list (`go test`, `npm test`, `pytest`, `git commit`, `git push` ...), and is `read` only when EVERY part only reads (`cat`, `head`, `tail`, `sed -n`, `grep`, `rg`, `ls`, `find` without `-exec`/`-delete`, `wc`, `git ls-files|status|log|diff|show`), with the file's base name when exactly one file is named; anything not surely so stays `command`. The last 40 steps and a counter per kind of the run are held in memory; after a restart, and for an agent that finished, the steps come from the END of the Bridge's own record of its newest session (at most 256 KiB, read once). A `turn_end` record now also holds the run's `model` and the Bridge's own `stop_reason` (`limit_turns`, `limit_budget`, `limit_time`), additive and not part of `read_session_history`. **`GET /api/state/live`** (on the console as well; `If-None-Match` answers 304) lists the agents the viewer may see, by the rule of Home and no other (an agent of somebody else is absent): `{agents: [{project, workspace, agent, state (working|idle|stopped), short_job, tool, model?, machine?, current?, since?, counts{kind: n}, steps[newest first], end?, tests_failed?}], more?}`, at most 64 agents and 128 KiB. `end` is how the last run of an agent that does not work ended: `finished`, `limit` (with `limit`: `turns`, `time` or `budget`), `failed`, `interrupted`, `restart` (cut by a restart) or `unknown`, with `at`. The `model` is the one the run's own init event named, in short form ("Sonnet 4.5"), absent when none was named: never the configured one in its place. LIVE-3 (#3003): `tests_failed` is `true` when tests failed and have not passed since (however many steps came after, in this run or an earlier one) and absent otherwise; the agent's own map keeps the tests station red meanwhile. LIVE-NITS (#3100), D252 (#3111): only a later test that ENDED WELL takes it away, not its start: a result that does not say `is_error: true` (`false`, or the field absent, which is optional and means no error; in the record any outcome but `error`). A test with no result yet changes nothing. Never in the answer: command text, addresses, prompts, tool output, paths. **`create_session` takes `short_job`** (with `project`): the agent's job in one or two words, 18 characters at most, one line, refused (`INVALID_INPUT`) when longer, never cut; it is kept with the agent in the workspace's record (`short_jobs` of the registry, written by the Bridge only), given back in the answer and in `short_job` above (without it: the workspace's name). Chat fills it in the person's language. OpenCode: not read (no step source without a new kind of call; DESIGN-QUESTION on #3001). FIX-3035 (review #3037): a part that starts with a `NAME=value` word is a `command` (it can make the program run another one); `time` only measures and is skipped; `rg --pre`, `rg --hostname-bin`, `sed -i`, `git ... --textconv` and `git ... -O` are not reads; `test` and `git` win over the other parts of a command ("by the first words of one of its parts": the counters say what the agent says it does, they are not an audit); a model is shown only in the two known shapes of Claude's ids, else it is absent; a `short_job` that the live address would not show (a `/` or `\`, a space around it, `.` or `..`) is `INVALID_INPUT` at `create_session`, so what is kept is what is shown. The session that seeds an agent after a restart is the newest transcript in the agent's own `claude` directory, which the agent can write; the Bridge's record it names is read only for the steps (kind, time, base name), so the most a changed name can do is show another session's steps on that agent's row.

`create_session {root, subdirectory?, title?, idempotency_key}` ->
`{session_id, root, directory, title, created: true, replay?: true}`. `session_id` is `opencode:<id>`.
`title` is what the session or its agent KEPT: empty today, as nothing keeps a title yet; **a title that was given gets a `title_note` of a Claude Code session (RUN-ANSWERS, #3019)** saying what became of it (it chose the new agent's name, or it was lost because the agent was named or there is no agent to name), never repeating its text; absent when none was given. `replay` is present, and `true`, only on an answer that is a recorded outcome returned again for the same
idempotency key and input (H5 live finding): every other field is the recorded output verbatim, so
`created` stays `true` on a replay. A first answer never carries it. The
input schema has no other property: a `prompt`, `permission`, `agent`, `model`, `parentID`,
`workspaceID` is rejected before the handler runs (the first prompt needs the O2
flag and slice S9, D16 Q7). `harness` is optional, `opencode` (the default) or `claudecode` (below).

**ADR-022 A1 WP3: `project` instead of `root`.** `create_session {project, subdirectory?, title?, idempotency_key}` opens a Claude Code session in the workspace of a cloned project
(`harness` defaults to `claudecode` when `project` is given; `opencode` stays `workspace_opencode_not_wired`). `project` is a name from `list_catalog`'s `projects`, validated by
`projects.ValidName`; a path, a URL or a bad name is `INVALID_INPUT`, and **`project` with `root` is `INVALID_INPUT`** (`give project or root, not both`). `root` is no longer a required property
of the schema: one of the two is. The answer for a project has **no `root`** (the clone root is operator configuration), `directory` is the subdirectory (or absent), and gains
`workspace {id, state, reason?, created, seeded, branch?, branch_unknown?, can_push, note?}`: `state` one of `creating running stopped dormant unknown`; `created` true when this call made the
workspace (a replay returns the recorded object); `seeded` is **false until the seed (WP2) exists** and `reason` is then `not_seeded` whatever else a source says (`untrusted_template` appears only for a seeded workspace; `no_github_login` is gone: it was never true, nothing reads a login, and a push by the agent is not how a branch leaves, `publish_branch` is); `branch` only for a seeded workspace and only when it matches `^[A-Za-z0-9][A-Za-z0-9._/-]{0,99}$` without `..`, `//`, `@{`
or a trailing `/`, `.` or `.lock`, else `branch_unknown: true`; `note` (WP5, ADR-033 A1) is **one fixed sentence**, present only when this call filled the workspace and the Bridge could not refresh its clone first: it says how old the copy is (rounded to minutes, hours or days; never git's words, a URL or a path); `can_push` is false unless seeded, a GitHub login is in the profile and the template is not `untrusted`. A project with no workspace
gets one only when `workspace.default_template` is set; otherwise `FORBIDDEN workspace_not_bound`, and so when no binding layer is wired. A binding that is not admitted now answers its
closed word (`root_replaced`, `project_state`, ...; see the project binding audit above). `list_catalog` gains `projects: [{name, state}]`, `state` `bound` or `bindable`, sorted by name,
at most 200, omitted when empty; a `bindable` project is listed only when a default template is set. No path, URL, remote, template or profile is in either answer.

**ADR-022 A2 slices 3 and 2 (SHARE-1, SPLIT-1): `agent` and `workspace`.** `create_session {project, workspace?, agent?, ...}`: both are names of `^[a-z][a-z0-9-]{0,15}$` (the schema's
pattern) and go only with `project`, else `INVALID_INPUT`; both are in the idempotency key's fingerprint. `workspace` (default `main`) names the project's workspace (container): a name that does
not exist is made, seeded from the project's clone like the first, **up to the number of workspaces the person set for the project in the console** (`max_workspaces`, default 1; Chat cannot change
it); one more is `FORBIDDEN` with the closed word `workspace_names_full` and the sentence "the project already has N workspaces, the most it may have; the number is set in the Cirak console only, on
the project's page (Workspaces, next to its limits)" and the names it has. **A further name is made only while the project has a live `main`** (FIX-2054): otherwise
`FORBIDDEN workspace_main_first` ("a further workspace is made only after the project's workspace main; open the project without workspace (or with workspace main) first", with the names it has), so
no create under another name can take the slot the default needs; an existing further name is always served. `main` has the workspace id of before; another name has the v2 id (ADR-022 A2 section 12). `agent` names the agent in that workspace (section 11).
The answer's `workspace` gains `name` (the workspace's name), `agent` and `directory` (`/work/<agent>[/<subdirectory>]`, never a host path). A source that serves only `main` refuses another name
(`FORBIDDEN workspace_not_bound`). `list_catalog`'s bound project gains `workspaces: [{name, state, agents: [{name, directory, running}]}]`, `main` first, then by name. MEMORY-GATE (task #2774) adds `memory_mib` and `agents_at_once` to each workspace (left out when not known), and a run's start may be refused `workspace_memory_low` when the host's free memory (or, beside other runs, the workspace's own) cannot take it: ADR-022-A2 section 13.

**SHOW-PROJ (D138): where a project's session is.** `get_session`, `list_sessions` and `find_sessions` of a Claude Code session of a project's workspace gain `project {name, workspace,
agent?, path}`: `name` is the project's registry name, `workspace` its workspace's name in the project (`main` for the first), `agent` the agent (`main` in a workspace made before ADR-022 A2,
whose one agent is the project's clone itself; else the directory `work/<agent>` the session is in) and `path` the path below the agent's clone of the project (`""` at its root). `agent` is
absent, and `path` is `""`, when the workspace's layout could not be read or the session is in `work/` itself and not in an agent's directory: nothing is guessed. Every other session has no
`project`. `directory` is unchanged (for such a session the relative path below the project, as since task #1882); the clone root, the state directory and any text from inside the container
are never told. Additive: no field changed or went away.

**LIVE-1 and LIVE-2 of the rc.23 live test (task #2120).** (1) A closed word of a workspace refusal in a `create_session` or `send_prompt` answer is followed by its **plain sentence**
(`internal/reasontext`): what happened and what the person, or the operator, can do; the word stays first (`FORBIDDEN <word>: <sentence>`), so a caller that matches on it still can.
`workspace_host_full` says the memory limits of the running workspaces in MiB, this workspace's, `workspace.host_memory_mib`, and the running workspaces by label (`<project>/<workspace>`,
or the workspace ID of one that is no project's; at most 12, then "and N more"), and the ways on: stop one, lower a project's memory limit in the console, raise the bound.
`workspace_disk_full` says the same in GiB against `workspace.host_disk_gib`; `workspace_quota` says which bound refused (the lifecycle file's `max_workspaces`, the free space of the
disk, with the GiB free and needed, or the lifecycle file's `workspace_start_per_hour` with its number: FIX-2142). `workspace_dormant` and `workspace_not_seeded` of the lifecycle manager
have their sentences too (a dormant workspace: no tool of this release wakes one, so the sentence names none). The numbers are counts and the labels are checked against their pattern; no path, daemon text or source text is in a sentence. A word without a
sentence keeps "<word>: the workspace could not be made or started"; a test reads every `Reason*` word of the provider, the lifecycle manager, the binding, the ensurer and the MCP tools
and fails on one without a sentence (the W6 delete words are never a create's or a send's answer), and on a sentence whose word none of them has. (2) `list_catalog` keeps a bound project's `workspaces` as the source gives them (cleaned: a name that is not one is dropped,
a state that is no word is `unknown`, an agent directory outside `/work` is dropped); the answer had rebuilt each project from its name and state only, so they never reached Chat.

**ADR-030 section 5 worker flow.** The create stays bare: the model/agent are chosen on the
**first `send_prompt`** of the returned session, after `get_harness_capabilities` has shown the
allowed models/agents and each agent's permission summary. The first prompt takes the same
authorization, allowlist and live-validation path as an existing session, and the execution view and
history carry the effective pair; the same session can be continued with a different pair.

**ADR-035 S1: `harness: "claudecode"`** (single_user mode with root admission only; otherwise `FORBIDDEN`
`claude_off`/`claude_two_user` and nothing starts). The path, the idempotency registry, `create_per_hour` (shared by both
harnesses: a Claude create counts against the OpenCode ones and the reverse) and the audit line are those above;
`max_sessions`/`max_total_sessions` count the root-admitted Claude sessions (caps per harness). The one native write is a
fixed no-tool one-turn bootstrap child with a fresh uuid; the answer adds `profile` (`read_only`; `worker` under a worker root and, since CHAT-TRUTH #2750, in a workspace with rights `work`, which was `read_only` beside `rights: work` before) and `tools` (a comma-separated list of what this session may do: `Read,Glob,Grep`, plus `Edit,Write,Bash` for `worker`) and the title is not stored.
A definite refusal by the adapter (nothing started: the path or lock check, child capacity, the history store, a uuid
collision) frees the key and does not cost the hourly unit. Once the bootstrap may have started, any failure, a panic
included, is `UNKNOWN_OUTCOME` and the key never starts a second bootstrap.
- **Synchronous, longer than the transport window.** The call waits for the bootstrap, up to `create_run_max` (120 s), but a
  response has only `execution.MaxWait` plus a margin (30 s) after the request body to be written. A bootstrap that outlasts
  that window loses its response while the record survives: call again with the **same** `idempotency_key` to read the
  recorded outcome (never a new key, which would start another bootstrap).
- **A caller that disconnects** mid-bootstrap is recorded `UNKNOWN_OUTCOME` (bootstrap outcome `unknown`) for good, even if
  the child later completes and the session is admitted: fail-closed, never re-evaluated; find the session through the
  catalog.
- **Before S4 (runbook).** `session_creation` reports `true` as soon as the adapter is single_user with a create root, but
  ADR-035 S4 has not yet settled U1 (`--session-id` writes the expected transcript), U7 (the reported `permissionMode`) or
  `--tools ""` on the pinned CLI. If any is false, every create ends `UNKNOWN_OUTCOME` (`identity_mismatch=true` or not
  admitted) and leaves a real session with its guard held. Until S4 passes, make the first Claude create on a new CLI pin a
  supervised canary and stop on the first `identity_mismatch=true`; clear a held guard with `cirak admin release-guard`.

**ADR-035 S2: the worker profile** (single_user only; absent keys keep every session on the read-only profile, today's argv byte
for byte). **It does not ship before ADR-035 S4:** the S4 probes and the seccomp unix-socket helper check (ADR-035 3.4 item 5) do
not exist yet, so while `harness.claude.worker_roots` is set `config check` and `doctor` print the warning "worker profile: the
sandbox helper and the S4 probes are not verified"; use it only for a supervised trial. A session gets the worker profile only
when its directory is under a worker root **and** Cirak created it there through `create_session` (the Q9 record under
`<state>/cirak/claude-worker-created`, written as the last create preflight step, before the bootstrap child); `create_session`
then reports `profile: "worker"`. The keys:

| Key (environment) | Default | Rule |
| --- | --- | --- |
| `harness.claude.worker_roots` (`CIRAK_CLAUDE_WORKER_ROOTS`) | absent: no worker profile | path list; each an existing canonical directory of `[A-Za-z0-9._/-]` whose last component is 1 to 8 `[a-z0-9]`, inside an `acl.roots` root, not overlapping a protected path, all direct children of one configured lifecycle root; refused for uid 0, in `two_user` mode and while the OpenCode layout in `harness.claude.deny_paths` is unknown |
| `harness.claude.worker_egress` (`CIRAK_CLAUDE_WORKER_EGRESS`) | **unset: no network for sandboxed commands** (an empty `allowedDomains`; ADR-035 3.4 item 7, an S4 U-item) | comma list of at most 32 host names, no scheme, wildcard, port or path; only together with `worker_roots`. ADR-035 recommends `github.com,api.github.com,codeload.github.com,proxy.golang.org,sum.golang.org`; it is not applied by default |
| `harness.claude.worker_account_extensions` (`CIRAK_CLAUDE_WORKER_ACCOUNT_EXTENSIONS`) | D81, **default false**. On: the worker's settings set `syncClaudeAiPlugins:true` and `disableClaudeAiConnectors:false`, and the init check accepts the pinned version's builtin plugins plus the names in the worker's approved set (`<state>/claude-worker-extensions/<w>.json`, `0600`, written only by `cirak claude extensions approve <w>`); a new plugin or MCP server ends the run `unknown` with `EXTENSIONS_UNAPPROVED`, names only. Off: only the builtin plugins and no MCP server are accepted. `disableAllHooks` stays true either way. Connector traffic goes through Anthropic and is not covered by `worker_egress`. |
| `harness.claude.worker_mcp_deny` (`CIRAK_CLAUDE_WORKER_MCP_DENY`) | D81: comma-separated claude.ai connector display names that never load (`deniedMcpServers` `serverName` `claude.ai <name>` and the permission deny rule `mcp__claude_ai_<name>__*`). Default: Indeed, ZipRecruiter, Expedia, Kiwi.com, lastminute.com, Windsor.ai, Remesh, Metaview, Crossbeam. The Cirak connector (`CIRAK MCP`) is always denied and is not listed here. At most 32 names of 1 to 64 letters, digits, space and `. + _ -`. |
| `limits.claude_worker_max_turns` (`CIRAK_CLAUDE_WORKER_MAX_TURNS`) | 300 | 1 to 1000; every run that works: a worker's and a workspace container's (RUN-LIMITS, #2773). Unset: the larger of 300 and `limits.claude_max_turns`, so an own value is never lowered |
| `limits.claude_worker_run_max` (`CIRAK_CLAUDE_WORKER_RUN_MAX`) | 3h | 1m to 24h (D233; it was 8h); every run that works (as above). Unset: the larger of 3h and `limits.claude_run_max` |
| `limits.claude_worker_max_budget_usd` (`CIRAK_CLAUDE_WORKER_MAX_BUDGET_USD`) | none | a decimal of up to 4 digits and 4 decimals (the read-only budget rule); every run that works (as above); unset: `limits.claude_max_budget_usd` |
| `limits.claude_worker_min_free` (`CIRAK_CLAUDE_WORKER_MIN_FREE`) | 4294967296 (4 GiB) | bytes free under the session directory; below it a worker start is `SESSION_LIMIT` `disk_low` |

- **ADR-035 S4 prerequisites in `cirak doctor` (#1100).** While `worker_roots` is set in `single_user`, `doctor` resolves the worker configuration as the start does and
  refuses, each with its remediation:
  - `bwrap` or `socat` missing from the worker child's PATH, or not a safe executable;
  - each worker's `CLAUDE_CONFIG_DIR` (`<state>/cirak/claude-worker/<w>`) and its parent not a real 0700 directory of the service user;
  - `<lifecycle>/.gh` and `<lifecycle>/.gh/<w>` not a real 0700 directory of the service user;
  - an entry in `<lifecycle>/.gh/<w>` that is not a 0600 regular file of the service user (or a 0700 directory);
  - a credential name (`.gh`, `hosts.yml`, `.git-credentials`, `.netrc`, `token`, `.config`, `.ssh`, `.aws`) directly in a worker root (a deliberately short list: `.env`, `.npmrc`, `.pypirc` are legitimate project files);
  - a worker gitconfig without `user.name` and `user.email`;
  - a worker identity equal to the service user's own global git identity (Q6 a).

  Whether the sandbox is **active** is always `UNVERIFIED` (only S4 probes d and e show it). With `--from-unit` the identity
  comparison is `UNVERIFIED` too. No credential is opened: entries are Lstat'ed, and only the two credential directories are listed by
  name (opened with `O_DIRECTORY|O_NOFOLLOW`, so never a file or a link). The maintainer steps are in `docs/runbooks/ADR-035-S4-live-check.md`.

  **As built, this is a further fixed command `doctor` runs** (besides `systemctl show` of `--from-unit` and the pinned `claude --version` /
  `claude auth status` probe of ADR-021 A1 S1): `git config --no-includes --file <lifecycle>/.gh/<w>/gitconfig --get user.name|user.email`,
  and for the comparison `git config --no-includes --global --get user.name|user.email`. git is found on the caller's PATH and run with a
  closed environment (`HOME` of the service user, `GIT_CONFIG_NOSYSTEM=1`, `PATH=/usr/local/bin:/usr/bin:/bin`, `LANG=C`, nothing
  inherited), no stdin, stderr discarded, a 5 s deadline, and an answer over 1 KiB or a non-zero exit is treated as unset. No other key
  is ever asked, and the values are compared, never printed. Whether the doctor may run read-only commands beyond `systemctl show`
  (ADR-027) is an open maintainer question (#1107); merge waits for it.

- **ADR-035 S3: the single writer.** Before every worker start, and every 30 s during a worker run, the Bridge scans its own uid's processes (`/proc`, Linux only, inside 2 s
  and 32768 pids) for an interactive `claude`: a process whose `exe` lies in the directory family of `harness.claude.command` or of any installed version (not only the pin), or
  `node` with a command-line element there, and whose working directory is the session directory, below it **or an ancestor of it** (a sibling and a string-prefix look-alike
  are not). It reads `exe`, `cwd` and, for `node` only, `cmdline`; it **never opens `environ`**. The Bridge's own children never count; a candidate that cannot be read counts as a
  possible holder; one that vanished mid-scan does not. A hit before the start is `SESSION_BUSY` (retryable), reason `interactive_holder`, the message naming the **process count only**;
  a scan that cannot finish is `SESSION_BUSY` `scan_incomplete`; with no process list the start is `FORBIDDEN` `scan_unavailable` (the worker profile is Linux-only). **Quiet transcript:**
  a transcript written after the end of the Bridge's last run on the session and within the last 120 s is `SESSION_BUSY` `transcript_active` (after a restart the Bridge has no last run, so
  any write in the window counts and the first start may be refused once); a transcript that cannot be inspected is refused the same way. **A holder that appears during a run** makes the
  Bridge interrupt **its own child** through the ordinary interrupt path: the execution ends `interrupted` with `stop_reason: "concurrent_writer"` (a new optional field of the execution
  views, omitted for every other execution) and the guard is released normally; the Bridge never signals the other process; a scan that fails mid-run does not interrupt. An `unknown` end keeps
  the guard (only the ADR-020 operator release frees it). The idempotency records of runs are kept in memory for the life of the process, so a driver's retry after the run cap plus an hour gets the
  recorded result; after a **restart** a retry with the same key is a new run, so a driver sends only when `get_session` says `idle`. Residual: a holder started and stopped between two scans
  is not seen.
- A worker start also refuses (`FORBIDDEN`, nothing runs) when `/tmp/cw-<w>` is a symlink, foreign-owned or not `0700`, when
  the pinned `settings.json` cannot be written, when `bwrap` or `socat` is not on the child `PATH`, and when an entry directly
  under the lifecycle root or its `.gh` has a name outside `[A-Za-z0-9._-]`: the refusal, `config check` and `doctor` name that
  entry (quoted, never a path); rename or remove it.
- A directory under a worker root outside `^/[A-Za-z0-9._/-]+$` is `INVALID_INPUT` `worker_path_charset`, never a fall back to
  the read-only profile.

- **Authority** is the lifecycle configuration plus the live directory (ADR-022 3.2), not the
  ACL: a created session is NOT in `CIRAK_ALLOWED_SESSIONS` and the existing tools do not act on
  it (ADR-022 3.2 O1/O2/O3 is undecided; until S9 the operator adds the ID to the ACL).
- `root` must equal a configured root path exactly (no trailing slash, no alias). `subdirectory`
  is relative and clean, without `..`, empty, `.` or control components, must already exist
  without symlink components, and at most `max_depth` levels deep (absent = 0: the root itself).
  The Bridge never creates a directory. The fully resolved canonical path is what is sent
  (`POST /session?directory=<path>`, body `{title?, metadata: {hb_origin: "bridge", hb_key:
  <first 16 hex of sha256(key)>}}`; nothing else, never the raw key).
- **Refusal causes.** The cause of an authorization refusal is internal (audit line and tests) except
  one closed word: a `FORBIDDEN` refusal whose cause is `unavailable` (a filesystem check of the
  directory, its Git metadata or the lifecycle root could not complete, for example a permission problem
  of the service user) ends its message with `(unavailable: a filesystem check could not complete; check
  the service user's read access to the lifecycle root, the directory and its Git metadata)`. No path is
  ever in a message, and every other cause keeps the message it had (H5 live finding F-H5-2: a lifecycle
  root the service user could only search made every create `FORBIDDEN` with no hint).
- **Startup check of the roots.** Each lifecycle root is opened at startup the way the request path opens
  it (`os.OpenRoot`, which needs read and search permission); a root the service user cannot open makes the
  Bridge refuse to start with `lifecycle roots: lifecycle root "<path>" cannot be opened by the service
  user ...`, never "start without it" (D22).
- **Order and errors** (every refusal up to the count makes no native call): input shape
  `INVALID_INPUT`; `CIRAK_READ_ONLY` `FORBIDDEN`; a recorded outcome for the same key is returned
  before any cap, the same key with another input `IDEMPOTENCY_CONFLICT`; root not configured or
  deeper than `max_depth` or not authorized `FORBIDDEN`, a Git top level missing or above the root
  `FORBIDDEN` (`non_git`), a `gitdir:`/`commondir` leaving the root `FORBIDDEN` (`not_in_root`), a
  missing path `NOT_FOUND`; `create_per_hour` reached `SESSION_LIMIT` (new code, retryable);
  then one bounded native read per configured root (5 s, fewer than 1000 entries each: a full window is "cap state unknown"; each root is checked against its startup identity first): `max_sessions`
  of the root or `max_total_sessions` reached `SESSION_LIMIT`; a count that is truncated, failed
  or unreadable is `SESSION_LIMIT` ("cap state unknown"), a count that timed out
  `UPSTREAM_TIMEOUT`, and neither writes anything.
- **The one native write** follows an identity re-check and is never retried or replayed: a
  timeout, a lost response, an unreadable answer or an answer without a valid session ID is
  `UNKNOWN_OUTCOME` (`retryable: false`; the message gives the `hb_key` hint to find a stray
  session through `list_catalog`), and the SAME key and input return that recorded outcome again
  without a second POST. A native 4xx/5xx is `UPSTREAM_FAILURE` and is not recorded (the
  caller's retry is a new request). A returned `directory` that differs from the requested path,
  or an identity that changed during the POST, is `UNKNOWN_OUTCOME` carrying
  `bootstrap_may_be_outside_root=true`; the session is not used.
- The idempotency registry and the hourly counter are memory-only (a restart resets them,
  ADR-022 3.3), the registry holds at most 10,000 records, and creates are serialized so the caps
  hold under concurrency.
- **Audit (ADR-022 S5).** Every call writes exactly one AUDIT-01 line `event=session_create`
  (message `session create`) on every return path (input refusal, `CIRAK_READ_ONLY`, a replay, a
  conflict, every path refusal, the caps, a count timeout, `UPSTREAM_FAILURE`, `UNKNOWN_OUTCOME`,
  success, a panic, and a call the SDK rejects against the input schema, which the AUDIT-01b
  middleware writes). It is written by the deferred step of `call`, before the result is
  returned. Keys: `tool=create_session`; `outcome` (`created`, `replay`, `rejected`); `accepted`
  (`true` exactly when not `rejected`); `error_code` (only when rejected; `INTERNAL` for a panic);
  `root_id` (the index of the configured root, 0-based, only once the root is resolved; never the
  path); `session_id` (`opencode:ses_...`, only when the native answer carried a well-formed ID:
  on success and on the directory-mismatch `UNKNOWN_OUTCOME`); `key_hash` (the first 16 hex
  characters of sha256 of the idempotency key, the same value as the `hb_key` hint; absent for a
  key outside 8 to 128 bytes, whose hash would reveal it); `limit_state`
  (`hour:N/M,root:N/M,total:N/M`, the counts at the end of the call, with the new session and this
  POST included on success, `?` for a count that was not established **and for the root and total
  counts after any `UNKNOWN_OUTCOME` (timeout, no valid ID, directory mismatch, a failure after the POST):
  a session may exist that the count did not include**, absent when the call stopped before the
  hourly counter); `bootstrap_may_be_outside_root=true` (only on that
  `UNKNOWN_OUTCOME`); `replay=true` (only when a recorded error is returned again, never for a waiter whose own
  wait timed out; a recorded success has `outcome=replay`); `principal`. Never logged: title, subdirectory text, prompt,
  the raw key, the root path or any native response text. The dashboard ring keeps the event and
  these keys. The archive and close lines are in the S6 entry below.
- The tool is registered only when the server has a create configuration, which `cmd/cirak` builds when
  `CIRAK_LIFECYCLE_CONFIG` is set and valid and the ingress is **not** read-only (D22,
  `cmd/cirak/lifecycle.go`). With the variable unset a deployed Bridge gains no lifecycle tool and keeps its
  base tools (twelve with `CIRAK_PERMISSION_RELAY=off`, thirteen with the default `reject_only` relay,
  `cmd/cirak/relay.go:12-32`); see "Registration and production wiring" for the full count.

### ADR-022 S6 and ADR-025: `archive_session`, `unarchive_session`, `close_session` (against a fake native; registered only when configured, wired by `cmd/cirak` from `CIRAK_OVERLAY_DIR`, D22)

`archive_session {session_id}`, `unarchive_session {session_id}` and `close_session {session_id}` ->
`{session_id, archived, changed, archived_at?, interrupt?}`. `session_id` is `opencode:<id>` (the input
schema has that one property, `SessionInput`), or, for `archive_session` and `unarchive_session` with the Claude adapter enabled, the
canonical `claudecode:<uuid>` (ADR-025 A1, D77; see the Claude bullet below). `archived` is the overlay state after the call;
`changed` is false for an idempotent no-op (archiving an archived session, unarchiving one that is not
archived); `archived_at` (RFC 3339) is set by `archive_session` and `close_session`; `interrupt`
(`interrupted` or `none`) is set by `close_session` only (a `failed` interrupt never reaches a result: the
call is refused and the overlay is unchanged).

- **Registration.** The three tools exist only when the server has an archive configuration
  (`Server.Archive`, which needs a validated lifecycle configuration and an overlay store that holds
  the write role). Without it none is registered (the handler itself refuses `INVALID_INPUT` "unknown tool"
  when the configuration is absent). `cmd/cirak` builds it when `CIRAK_LIFECYCLE_CONFIG` is set and valid
  **and** `CIRAK_OVERLAY_DIR` names a valid overlay directory (ADR-025 Q5/Q6, D22): the directory is
  absolute, a real directory (no symlink in the final component), owned by the service user, mode `0700`; an
  invalid directory or an invalid overlay file is a startup error for the writer (D18 Q3). Not registered on a
  read-only ingress (the overlay is then opened as a reader for `list_catalog` and the dashboard only), and not
  registered by a second writer that did not get the overlay write lock (ADR-025 4.3); that second writer still
  refuses `send_prompt` to an archived session, from a snapshot a poller refreshes every 250 ms on top of the
  overlay's own once-a-second stat poll (about 1.25 s after the lock holder's archive; an unreadable file keeps the
  last good snapshot, ADR-025 4.4). `CIRAK_OVERLAY_DIR`
  set without `CIRAK_LIFECYCLE_CONFIG` is a startup error.
- **The overlay is a label store, never an authority** (ADR-025 5). It lives in the Bridge's own
  `overlay.json` (strict JSON, checksum, at most 1000 entries and 512 KiB, D18 Q10): an archived
  session is hidden from `list_catalog` unless `include_archived` is true (D16 Q5) and from the dashboard
  (`archived=1` shows it), and `send_prompt` to it is refused `FORBIDDEN` with reason `session_archived`
  from an in-memory snapshot with no I/O and no native call (D18 Q1). `list_sessions`, `find_sessions`,
  `get_session` and `get_repository` are unchanged (D18 Q2); no authorization decision reads the overlay.
- **A Claude Code session (ADR-025 A1, D77).** The overlay entry is the canonical `claudecode:<uuid>`. The same guards as an OpenCode
  session (read-only, the Claude ACL or root admission, a lifecycle root with the `archive` mode, the overlay write role, the shared cap,
  the re-check before the write), with "idle" meaning: the Claude executor's lifecycle reservation is taken (refused `SESSION_BUSY` while
  a Bridge run holds the session; a new run is refused `SESSION_BUSY` while it is held) and the single-writer scan (ADR-035 S3a) answers
  `none`, before and again right before the write. `found` is `SESSION_BUSY` reason `interactive_holder` (no pid); anything else is
  `FORBIDDEN` reason `holder_scan_unknown` (the two-user mode has no scan and never archives a Claude session). No native transcript read and
  no write outside the overlay. A new run on an archived Claude session is refused `FORBIDDEN` reason `session_archived` (a replay of an
  earlier key is still returned). The dashboard hides an archived Claude row like an OpenCode one. `close_session` is OpenCode-only.
  **Downgrade:** a binary from before A1 reads an overlay holding a Claude entry as invalid (fail closed); unarchive the Claude sessions
  before a downgrade.
- **No native write for archive or unarchive.** The preconditions are native READS. `close_session`
  makes at most one native write, the `POST /session/:id/abort` of the existing interrupt path, and only
  while a Bridge execution holds the session's guard.
- **Order and errors** (for `archive_session` and `unarchive_session`, every refusal up to the reservation makes
  no native write; for `close_session`, only the refusals **before its interrupt step** make none, because
  the interrupt, which can send the native abort POST, runs before the reservation: a refusal at the interrupt
  step or after it may already follow that abort):
  `CIRAK_READ_ONLY` `FORBIDDEN`; not an `opencode:ses_...` session ID `INVALID_INPUT` (a `claudecode:` ID too:
  "claudecode sessions are not enabled on this Bridge"); outside the static ACL the
  existing refusals; lifecycle authorization with the `archive` mode: a missing directory `NOT_FOUND`, a
  bad input `INVALID_INPUT`, any other refusal `FORBIDDEN`, an unfinished directory check
  `UPSTREAM_TIMEOUT` (retryable); the overlay unreadable or this process without the write role
  `UPSTREAM_FAILURE` with reason `overlay_unavailable`. Then, for `close_session` only, the interrupt (below).
  Then the lifecycle reservation (a held execution guard or another lifecycle change `SESSION_BUSY`),
  then native reads, all fail-closed: the session not idle, a pending permission, an unfinished history
  message or an unreadable one, or a running child session `SESSION_BUSY`; an unreadable status, permission
  list or session tree (or a tree of 1000 sessions or more) `UPSTREAM_FAILURE`. Then the cap, a re-check of
  the authorization and of the native state, and the one overlay write.
- **Cap (D16 Q3).** `archive_per_hour` (default 10) is **one** hourly window shared by the three tools and
  by successful and failed overlay writes alike. A call is counted by `charge`, which runs after the first
  native preconditions and **before** the authorization/native re-check and the overlay write, so a failing
  write, and an idempotent no-op (archiving an archived session, unarchiving one that is not archived), spend
  budget too; a call refused earlier is not counted. The window is memory-only, a restart resets it. Reached: `SESSION_LIMIT` (retryable). A full overlay
  (1000 entries or 512 KiB) is `SESSION_LIMIT` too; entries are never dropped silently.
- **Overlay write errors.** A rename that fails changes nothing (`UPSTREAM_FAILURE`, reason
  `overlay_unavailable`); a write whose outcome is unknown (directory fsync, a hung rename) is
  `UNKNOWN_OUTCOME` with reason `overlay_uncertain` (D18 Q13): read `list_catalog` with
  `include_archived`, and repeat the call, which is idempotent; a call that cannot take the overlay's
  write lock within its bound because a previous write has not returned is `UPSTREAM_TIMEOUT`
  (retryable). The published snapshot never changes before the rename.
- **`close_session` is the interrupt, then the archive (D16 Q8).** If a Bridge execution holds the session's
  guard, the call validates the session, runs the manager's own `Interrupt` (no second audit line), and
  waits (5 s) until the execution is `interrupted`, `completed` or `failed` **and** the guard is released;
  `interrupt` is then `interrupted`. With no execution holding the guard it behaves as `archive_session`
  (`interrupt` is `none`). A failed or uncertain interrupt leaves the session un-archived: an execution that
  settled in the meantime answers `INVALID_INPUT` ("execution already terminal"), a submission still in
  progress `SESSION_BUSY`, one that does not settle within the bound `UNKNOWN_OUTCOME`. **The interrupt is
  not rolled back:** the call may interrupt a running execution and then still refuse the archive (a
  prompt raced in or another reservation `SESSION_BUSY`, a failed precondition, the cap `SESSION_LIMIT`, an
  overlay write failure or uncertainty); the execution stays interrupted and the caller reads the state
  and retries. `close_session` never deletes or abandons anything natively.
- **Audit (ADR-025 4.6).** Every call writes exactly one AUDIT-01 line (message `session lifecycle`) on
  every return path: `event` is `session_archive`, `session_unarchive` or `session_close`; `tool`;
  `outcome` (`archived`, `already_archived`, `unarchived`, `not_archived`, `closed`, `rejected`);
  `accepted`; `error_code` and `reason` (only when rejected); `session_id` (only when well formed);
  `root_id` (the index of the configured root, never a path); the closed counters `overlay_generation` and
  `overlay_entries` after the call; `archived_in_window` (when the call was counted); `interrupt`
  (`close_session` only); `principal`. Never logged: a path, a title, free text or the file contents. The
  dashboard ring does not keep these events until its allowlist is amended.
- **Not verified.** Everything above is tested against a fake native and the real overlay store; no live run
  was made (the live behaviour of an archived session on the native side is UNVERIFIED).
- **Sources (base `ebb2ce3`).** `internal/mcp/server.go:41-43,148-160,330-343` (registration, audit
  hook), `internal/mcp/archive.go:20-31,83-93,125-137,162-180,199-274,279-325,331-369` (output, errors, cap, order,
  preconditions, interrupt), `internal/mcp/audit.go:265-343`, `internal/overlay/overlay.go:41-43,609-720`
  (bounds, change and commit), `internal/execution/manager.go:282` (`session_archived`),
  `internal/execution/lifecycle.go:30-44` (reservation), `internal/mcp/catalog.go:225-238`
  (`include_archived`).

### Registration and production wiring of the five lifecycle tools

| Tool | Registered when (`internal/mcp/server.go`) | Built by `cmd/cirak` (D22, `cmd/cirak/lifecycle.go`) |
|---|---|---|
| `list_catalog` | `Server.Catalog != nil && Server.Catalog.Roots != nil` (`:330`) | `CIRAK_LIFECYCLE_CONFIG` set and valid; also on a read-only ingress |
| `create_session` | `Server.Create != nil` (`:335`) | the same, and the ingress is not read-only |
| `archive_session`, `unarchive_session`, `close_session` | `Server.Archive != nil` (`:340`) | the same, plus a valid `CIRAK_OVERLAY_DIR`, not read-only, and this process holds the overlay write lock |

The lifecycle surface is enabled by default (D22): no extra switch. `lifecycle.FromEnv` and
`CIRAK_OVERLAY_DIR` are read at startup; unset, lifecycle is inert; an invalid value refuses to start.
The startup log names the registered lifecycle tools and the root count (no path). **Tool counts** (the base
is twelve since ADR-034 S1 added `wait_execution` to the original eleven; `reply_permission` is the thirteenth under the default `reject_only` relay, `cmd/cirak/relay.go:12-32`):

| Configuration | `CIRAK_PERMISSION_RELAY` default | `=off` |
|---|---|---|
| no `CIRAK_LIFECYCLE_CONFIG` | 13 | 12 |
| config, no overlay | 15 (`list_catalog`, `create_session`) | 14 |
| config and overlay (writer with the lock) | 18 | 17 |
| config, read-only ingress (with or without overlay) | 14 (`list_catalog` only) | 13 |
Operator view: `docs/deploy/SESSION_LIFECYCLE_RUNBOOK.md`.

A root with the `delete` mode adds `delete_session` (ADR-036 S1, below) to the "config and overlay" row: one more tool for the overlay
write-lock holder, none on a read-only ingress. The delete mode without `CIRAK_OVERLAY_DIR` refuses to start (delete is archive-first).

### ADR-036 S1: `delete_session` (OpenCode only; against a fake native; registered only when configured)

`delete_session {session_id, confirm_session_id, confirm_tree_size, idempotency_key}` ->
`{session_id, deleted: true, tree_size, root, not_removed: ["snapshots","logs","remote_share_unverified"], human_verified: false, replay?}`.
The schema rejects every other property (no title, pattern, list, `force`, directory or harness override); `confirm_tree_size` is 1 to 200.

- **What it removes.** Exactly one native write, `DELETE /session/<id>?directory=<the admitted session's canonical directory>` on the
  pinned OpenCode 1.19.x route (a bare JSON boolean body; anything else, the newer `204` route included, is not the pinned shape). It
  removes the native session records and messages of the session **and of its whole child tree**. It never removes the working
  directory, repository files, Git data, worktrees, snapshots or any file outside OpenCode's database; it never deletes a project, an
  audit line or the overlay journal. It is irreversible: there is no trash and no undelete.
- **Disk space.** The native delete removes rows inside OpenCode's SQLite database (`opencode.db`); SQLite keeps the freed pages
  in the file for reuse, so the file does not shrink and the disk space is not returned at once. Returning it is an operator
  window with OpenCode stopped: `sqlite3 opencode.db 'PRAGMA wal_checkpoint(TRUNCATE); VACUUM;'` (with a backup first). The Bridge
  never runs it, never opens the database and reports no freed bytes.
- **Registered when** `Server.Delete != nil` and not read-only: built by `cmd/cirak` only when a lifecycle root has the `delete` mode,
  `CIRAK_OVERLAY_DIR` is set and this process holds the overlay write lock. Under `CIRAK_READ_ONLY` the tool is absent and a call is
  `FORBIDDEN`. A `claudecode:` id takes the Claude path below (ADR-036 S2, D75 item 3, D77) when the Claude adapter is enabled and the id
  is canonical; otherwise it is `FORBIDDEN` `claude_delete_unsupported`.
- **Configuration** (lifecycle file): `"delete"` in a root's `modes` (separate from `archive`); `delete_per_hour` (default 20, 1 to 200,
  counts **sessions removed**, not calls); `delete_min_archived_hours` (default 24, 1 to 720). `0` needs
  `delete_unsafe_no_archive_wait: true` as well, and either alone is a startup error: the window is the main control against a
  prompt-injected caller.
- **Guards, in order, all fail-closed; nothing is written on any refusal:**
  1. the attempt writer is not latched (`UPSTREAM_FAILURE` `audit_unavailable`, before any native read);
  2. `deleted.json` is usable (`UPSTREAM_FAILURE` `delete_state_unavailable`, before any native read);
  3. the session is not on the operator's static ACL (`FORBIDDEN` `static_acl_session`, even under a delete root);
  4. the root's own `GET /session/<id>` (`NOT_FOUND` wins over an empty children answer) and `Authorize(dir, delete)`: the ADR-022
     3.2 path, symlink, Git top level and identity rules (`FORBIDDEN`, for example `non_git`);
  5. **archive-first:** the session is overlay-archived and `max(archived_at, delete_enabled_at(root)) + delete_min_archived_hours`
     has passed (`FORBIDDEN` `archive_first`, with the eligible time). `delete_enabled_at` is recorded once per root in `deleted.json`
     at the first start with the delete mode and never moves forward, so sessions archived before delete existed get the same window.
     A root without a recorded time refuses (`delete_state_unavailable`), never "long ago";
  6. the tree, read through `GET /session/<id>/children` breadth first (the relation the native delete walks: no limit, no directory
     filter; never `GET /session`), at most 200 sessions and depth 16, a node seen twice counted as over (`FORBIDDEN`
     `tree_too_large`); an unreadable answer is `UPSTREAM_FAILURE`. Every child passes rules 3 and 4 on its own canonical directory
     and the caller's ACL scope, or the whole tree is refused (`FORBIDDEN` `child_outside_delete_root` or `static_acl_session`);
  7. **typed confirmation:** `confirm_session_id` equals `session_id` byte for byte and `confirm_tree_size` equals the live tree size
     (`INVALID_INPUT`);
  8. **idle tree:** every node native idle or absent, no pending permission, no unfinished assistant message, no Bridge execution
     (`running`, `submitting`, `unknown`) or reservation holding it (`SESSION_BUSY`). There is no force path: an `unknown` guard is
     released by the operator's `release_guard` first. These reads share one 10 s budget (`UPSTREAM_TIMEOUT`);
  9. the lifecycle reservation of every node (a concurrent prompt gets `SESSION_BUSY`);
  10. **cap:** the tree size is charged against `delete_per_hour` over a sliding hour (`SESSION_LIMIT`; a tree larger than what is left
      of the hour, or than the cap, never fits). Units are kept on `deleted` and `UNKNOWN_OUTCOME` and given back on every refusal
      before the write;
  11. the re-check under the reservation: rules 4, 5 and 8 again, then **the last tree read is the last step before the write**; any
      added or removed id is `INVALID_INPUT` `tree_changed`;
  12. the intent line (below); if it is not written, `UPSTREAM_FAILURE` `audit_unavailable` and no `DELETE`.
- **One write, never retried, the outcome proved.** A timeout or lost response is `UNKNOWN_OUTCOME`, never retried. After the
  `DELETE` the Bridge reads `GET /session/<id>` for every node of the confirmed tree: `deleted` only when every read is `NOT_FOUND`. A
  node still present, a failed read, a `false` body or a native `404` on the `DELETE` (after the pre-read found it) is `UNKNOWN_OUTCOME`.
  The same `idempotency_key` returns the recorded outcome (`replay: true`, no native call); a key reused for another request is
  `INVALID_INPUT`. The record is memory only: after a restart the same key runs every guard again, and a root already gone answers
  `NOT_FOUND`.
- **Tombstones.** After a proved deletion every node gets a tombstone (id and time) in `deleted.json`, beside `overlay.json` under the
  same lock, atomic rename and fsync; `list_catalog` never lists a tombstoned session from a stale copy. `overlay.json` stays version 1,
  so a rollback keeps the archive tools and only ignores `deleted.json`. A tombstone that cannot be written still returns `deleted` (the
  native row is gone) and is logged. An unreadable, corrupt, oversize or unwritable `deleted.json` refuses every `delete_session` and
  makes `delete_preview` `unavailable`; the archive tools are unaffected.
- **A Claude Code session (ADR-036 S2, D75 item 3, D77).** `delete_session {session_id: "claudecode:<uuid>", confirm_session_id,
  confirm_tree_size: 1, idempotency_key}` removes, once, the session's documented local data under the configuration directory of its
  admitted chain (`projects/<name>/<uuid>.jsonl` last, `projects/<name>/<uuid>/`, `file-history/<uuid>/`, `uploads/<uuid>/`,
  `dev-mods/<uuid>/`). Every path is reached fd-relative from `/` with `O_NOFOLLOW`, each component of the admitted chain still with its
  admitted device and inode; inside a session directory a non-directory entry (a symlink included) is unlinked, never followed. It never
  touches `session-env/`, `shell-snapshots/`, `history.jsonl` lines or the temp-directory scratchpad, nor anything outside the
  configuration directory; `not_removed` is `["session-env","shell-snapshots","history.jsonl_lines","temp_scratchpad",
  "single_session_hand_delete_unverified"]` (ADR-036 C3, C8, C9). Guards: rules 1 to 3 as above; the session must be **admitted by root**
  (the Claude root admission; a static-ACL session is `static_acl_session`, one without a resolved transcript `claude_delete_unsupported`);
  rule 4 is `Authorize(dir, delete)` on its resolved directory; rule 5 (archive-first, on the `claudecode:` overlay entry of ADR-025 A1);
  `confirm_tree_size` must be 1; the Claude executor's lifecycle reservation (a Bridge run holding the session is `SESSION_BUSY`, and no run
  starts during the call); the single-writer scan (ADR-035 S3a): `found` is `SESSION_BUSY` `interactive_holder` (no pid), anything but
  `none` is `FORBIDDEN` `holder_scan_unknown` (the two-user mode has no scan and never deletes a Claude session); the removal's own read-only
  check (a symlinked, wrong-type or other-device component, or a chain that changed since admission, is `FORBIDDEN`
  `store_component_unsafe`; more than 20000 entries or depth 32 is `FORBIDDEN` `tree_too_large`); one unit of `delete_per_hour`; the
  re-check under the reservation (the authorization, the admission with the same directory and transcript, archive-first, the scan, and the
  removal's check on the fresh admission as the last step); the intent line. The removal is never retried: every target is read again,
  `deleted` only when all are absent, otherwise `UNKNOWN_OUTCOME` with `still_present`. A proved removal tombstones the id.
  `get_session` of such a session under a delete root carries `delete_preview` (`tree_size` 1, `eligible_at`, `blocked_by`
  `archive_first`, `session_busy` for a Bridge run, `static_acl_session` or `claude_delete_unsupported`); the preview runs no scan and
  no filesystem walk. The audit `session_id` of a delete line is `opencode:ses...` or the canonical `claudecode:<uuid>`. Single-session
  removal by hand is not documented by Claude Code (C8): the live behaviour is UNVERIFIED.
- **Audit (guard 11).** `event=session_delete tool=delete_session` lines go through the failure-reporting attempt writer of
  `internal/audit` (never `slog.Info`): `phase=attempt` ("session delete attempt") before the `DELETE` with `session_id`, `root_id`
  (the root's index), `tree_size`, `archived_hours`, `key_hash` (first 8 bytes of the key's SHA-256) and `principal`;
  `phase=result` ("session delete result") with `outcome=deleted` or `outcome=unknown error_code=UNKNOWN_OUTCOME still_present=N`;
  `phase=refused` ("session delete refused") with `error_code` and `reason` for a refusal before any intent line. Every line carries
  `human_verified=false` and never a title, a path or message text. A result line that cannot be written after the `DELETE` still
  returns the result. **The latch is process-wide:** a failed or timed-out delete line also refuses `reply_permission` until restart,
  and a failed permission-reply line refuses `delete_session` the same way (one journal, one latch). The crash signature is a
  `phase=attempt` line with no `phase=result`; the operator reconciles it from the journal, the Bridge never replays it.
- **Per-call approval.** The tool carries `destructiveHint: true`. Configure claude.ai per-call approval for `delete_session`, as for
  `reply_permission`; the server cannot verify that a human approved (`human_verified=false`). **Residual:** a Chat client with no
  per-call approval can delete up to `delete_per_hour` eligible sessions an hour.
- **Workers never call it** (ADR-036 section 6). This is procedural: a worker holding the same bearer token, on the shared OS user
  (ADR-035 Q10), is indistinguishable from Chat to the Bridge; guards 5 to 8 bind every caller.
- **`get_session` `delete_preview`** (read-only, only for a session under a delete-mode root; a hint, never a grant):
  `{state: "ok", tree_size, child_ids?, other_children?, eligible_at?, blocked_by?}`. `child_ids` lists only children this caller
  could authorize (root admission, inside its ACL scope, the delete mode on their directory); every other child is only counted in
  `other_children` with `blocked_by: "tree_not_deletable"`, never with an id, a directory, a title or a per-child reason. `tree_size` is
  the total, for the confirmation. `blocked_by` is one of `static_acl_session`, `tree_not_deletable`, `archive_first`, `session_busy`.
  Its own budget is 50 sessions, depth 8 and 2 s, with the status and permission lists read once; over a bound it is
  `{state: "too_large_or_slow", tree_size_at_least: N}` with no ids, and a failed read is `{state: "unavailable"}`. `get_session` never
  fails because of the preview. The field is declared in the shared session output schema; only `get_session` sets it.
- **The two live shapes of PR #1005** are refused as ADR-036 resolves them: a session whose directory is not a Git top level is
  `FORBIDDEN` (`non_git`, rule 4), and one whose native history has an unfinished assistant message is `SESSION_BUSY` (rule 8), with
  or without a live execution, exactly as `archive_session` refuses them.

### ADR-036 S3: idle auto-archive (off unless configured; never removes anything)

- **Configuration** (lifecycle file): `auto_archive_idle_days`, absent = off; 1 to 365. `0`, a non-integer, the key with no `archive`-mode
  root, or the key without `CIRAK_OVERLAY_DIR` is a startup error (and a `cirak config check` error). No auto-delete key exists.
- **Runs** in the process that holds the overlay write lock, never on a read-only ingress: a pass a minute after the start, then hourly.
- **A pass** archives every **top-level** session of an `archive`-mode root, admitted by the static ACL, whose native `time.updated` is at
  least that many days old and that is not archived yet, the most idle first, each through `archive_session`'s own path: authorization
  (`non_git` refused), reservation, preconditions (busy, pending permission, unfinished native message, running child: `SESSION_BUSY`),
  `archive_per_hour` (shared with the manual tools; the pass stops at `SESSION_LIMIT`), re-check, one overlay write. A session with no
  usable native time is never idle; a root whose list cannot be read completely (an error, or over the 1000-session window) is
  skipped for that pass.
- **An operator's `unarchive_session` sticks** (review #1136 P2, planner decision of task #1137): before the overlay changes it records
  the session's native `time.updated` in `unarchived.json` (beside `overlay.json`, same write discipline, at most 1024 records); the pass
  skips the session until its native time moves past that value. A failed record write refuses the unarchive (the session stays
  archived); an unreadable record stops the pass.
- **Audit:** the `session_archive` line of a manual archive, plus `trigger: auto_archive_idle`, principal `bridge:auto_archive`; one
  `auto-archive pass` count line per pass that found candidates.
- **Never removes** (D65 Q4): no native write (proved by a counting fake; the AST check of `autoarchive.go` is a tripwire, not a
  proof); removal stays an explicit `delete_session` call. No console action.

### ADR-038 W1: workspace templates, `workspaces.json` and configuration keys (host provider only; nothing runs a workspace yet)

- **Keys** (config file; absent means the host provider and changes nothing): `workspace.provider` (`host`, the default; `docker`; `kubernetes`, which needs `workspace.kubernetes.parts_image` and runs in the cluster with its pod's service account: K8S-6, ADR-038 A16),
  `workspace.templates_file`, `workspace.state_dir`, `workspace.artifact_dir` (absolute clean paths), `workspace.docker.host` (`unix://` and an absolute clean socket path, never
  `/var/run/docker.sock` or `/run/docker.sock`, and only with `docker`). `docker` needs the other four. A key that is set is checked whatever the provider. **The Docker provider
  did not exist at W1 (a complete `docker` configuration is refused at startup and by `cirak config check` as built at W1); since WIRE-1a (task #1508) one that passes every check is accepted** (see the WIRE-1a note below).
- **Registry keys (ADR-038 A1 RG1, task #1344; validation only, docker provider only):** `workspace.registry_allow` (comma list of lower-case `host[:port]`, at most 32; absent means no restriction) and `workspace.own_registries` (JSON array of 1 to 8 `{"host", "credential_file"}`; the credential is only an absolute file reference, never a value; mode 0600 or 0400, the process user, never opened by the check; TLS required, no insecure switch). A template's `registries.own` entries must name a configured own host; every image is `name@sha256:<64 hex>` and must come from a registry the template reaches. See ADR-038 A1 "As built: RG1".
- **Templates file** (section 5): strict JSON (the config file's rules: at most 1 MiB, mode 0600, the process user, no symlink; no unknown, duplicate or miscased key, no null).
  `image` is `name@sha256:<64 lower-case hex>` (a tag, or a tag next to a digest, is refused); `harnesses` a non-empty set of `claudecode` and `opencode`; `cpus`, `memory_mib`, `pids`,
  `disk_gib` required whole numbers from 1 to 8, 32768, 4096 and 200; `egress` exact host names (default: ADR-035 Q8's list; `[]` is none); `secrets` only `gh_dir` and
  `claude_config_dir`, each only the word `worker`. At most 32 templates.
- **A lifecycle root's `template`** names a template and is refused with the host provider or an unknown name; a root without one stays host mode. The lifecycle file also
  accepts `idle_stop_minutes` (10 to 1440, 60), `dormant_after_days` (1 to 365, off), `delete_after_days` (7 to 365, off), `max_workspaces` (1 to 64, 24 since ROOM, D222; 8 before),
  `workspace_create_per_hour` and `workspace_start_per_hour` (1 to 100, 5 and 20), `artifact_max_bytes` (1 MiB to 50 GiB, 2 GiB): parsed and bounded, read by nothing yet (W5, W6).
- **`workspaces.json`** (section 6.4) in `workspace.state_dir`: a separate strict file, version 1, mode 0600, the overlay's lock, a private temporary file, fsync, rename and directory
  fsync; at most 256 records and 256 KiB (a put past the count is a refusal, never a drop; known limit: it reads its keys case-insensitively, as `deleted.json` does, see ADR-038 "Review roll-up"). An invalid file is an error, never an empty state: the workspace operations that depend on
  it refuse (`UPSTREAM_FAILURE workspace_unavailable`), a host root never reads it. An older binary ignores the file.
- Live behaviour: none exists yet (UNVERIFIED by definition); fakes and temporary directories only.

### ADR-038 WIRE-1a (task #1508): the Bridge builds the Docker provider for Claude Code

- **Key:** `workspace.profile_secrets` (`CIRAK_WORKSPACE_PROFILE_SECRETS`, `1` or `0`, default `0`, docker only): opens the secrets gate of ADR-038 A2 section 5, so that a harness profile's secrets (a Claude token or login, a GitHub token, an OpenCode key) are put into a workspace. Closed: a profile with a secret is refused `profile_secrets` and a profile without one works. Any other value, or `1` with the host provider, is refused at start with a message naming the key. Turn it on only after the two probes of the W7 runbook (8.1) have passed on the host; `cirak config check`, `cirak doctor` and the console's profile pages say whether it is open, and `doctor` names the probes while it is.
- **Key:** `workspace.apps_dir` (`CIRAK_WORKSPACE_APPS_DIR`, an absolute clean path, docker only, optional): the host directory of Cirak's parts (A1 VP1). Without it a Claude run in a workspace is refused with `apps_volume`.
- **Key:** `workspace.egress_proxy_image` (`CIRAK_WORKSPACE_EGRESS_PROXY_IMAGE`, `name@sha256:<64 hex>`, docker only; EGRESS-CLAUDE, D106): the image of the per-workspace egress proxy (ADR-038 7.4), built from `deploy/cirak-egress-proxy`. **Required** when any template calls a model (every template does): the Bridge refuses to start without it, in a line that starts `workspace.egress_proxy_image is required`. The older `docker.OpenCodeConfig.ProxyImage` is still read when this is unset; two different images are refused.
- **Key:** `workspace.default_template` (`CIRAK_WORKSPACE_DEFAULT_TEMPLATE`, a template name of the templates file, docker only, **unset in the product**; ADR-022 A1 WP1, task #1810, D117): the template of a workspace that Chat binds to a cloned project, which names none (a template is not Chat's choice). Unset: Chat opens only projects that are already bound. A name other than `untrusted` is the operator's statement that he trusts the build files of every project under `projects.remote_allow`; `cirak config check` warns on it. A name that is not in the templates file refuses the start.
- **Key:** `workspace.opencode_in_workspaces` (`CIRAK_WORKSPACE_OPENCODE_IN_WORKSPACES`, `1` or `0`, default `0`, docker only and only with `workspace.egress_proxy_image`; ADR-038 A19 part 3, task #3201; class second yes): gives the provider the exec relay for OpenCode, so a template with the `opencode` harness and `apps.opencode` (the parts volume built with `cirak workspace apps build --opencode FILE`) can run the operator's own OpenCode in its container, and the container's egress proxy allows the exact model host of each account the profile holds a key for (table in `internal/workspace/docker/modelhosts.go`; a template with no host to allow is refused with `workspace_no_model_host`). An OpenCode create on a templated root is still refused: with the key on, as `workspace_opencode_one_agent` (an OpenCode agent has a container of its own; part 4 opens it), with it off as `workspace_opencode_not_wired`. Any other value, or `1` with the host provider or with no proxy image, is refused at start with a message naming the key.
- **Key:** `workspace.code_server_exec_relay` (`CIRAK_WORKSPACE_CODE_SERVER_EXEC_RELAY`, `1` or `0`, default `0`, docker only; ADR-038 A1 CS2, task #1735): lets the editor of a workspace whose template has `apps.code_server` be reached through the wrapper's relay exec, and starts code-server in the workspace on the first connection (`cirak-ws-run serve-code`), stopping it after the template's `apps.code_server_idle_minutes` (5 to 480, default 30) with no connection. Closed: the editor stays unreachable. Any other value, or `1` with the host provider, is refused at start with a message naming the key. OpenCode stays refused. The failed start is the closed reason `workspace_code_server_start`.
- **Key:** `workspace.host_memory_mib` (`CIRAK_WORKSPACE_HOST_MEMORY_MIB`, a whole number of MiB from 256 to 16777216, docker only, **unset in the product**; ADR-022 A2 section 5.4, LIMITS-1, task #2011, D139): the most the memory limits of the **running** workspaces may add up to. Unset, it is three quarters of the host's memory, read once at start-up from `MemTotal` of `/proc/meminfo` (an unreadable file gives the smallest bound, 256 MiB: never "no limit"). A start that would pass it is refused `workspace_host_full` ("The host has no room for this workspace's memory; stop another workspace or lower a limit."), and the console refuses a project's limits that would pass it for the project's running workspaces, with the numbers. A limit is a cap, not a reservation: the sum bounds the overcommit.
- **Key:** `workspace.host_disk_gib` (`CIRAK_WORKSPACE_HOST_DISK_GIB`, a whole number of GiB from 1 to 1048576, docker only, **unset in the product**; ADR-022 A2 sections 5.4 and 12, SPLIT-1, task #2047): the most the `disk_gib` of the workspaces that are **not deleted** may add up to. Unset, it is the size of the state directory's file system less 10 GiB, read once at start-up (a size that cannot be read gives 1 GiB: never "no limit"). A create that would pass it is refused `workspace_disk_full`, and the console refuses a project's `disk_gib` that would raise the sum past it (`disk_full`, with the bound and the sum). Under an xfs project quota on the state directory the sum is not counted (the quota is the bound).
- **A project's number of workspaces (SPLIT-1, D136):** `max_workspaces` in the same `limits` object (0 or absent is 1, at most 16), set only in the console; the form and `POST /projects/{name}/limits` carry **six** whole numbers since SPLIT-1 (the five below and `max_workspaces`), a body of five is `body`.
- **How long agents work, set in the console (LIMITS-IN-CONSOLE, #2839, D228, D233).** The most steps and the most hours an agent may work in one run of a workspace's container, for the whole Cirak and, where a project names its own, for that project. **The common value** is in the projects registry file (`common`: `{"steps":n,"hours":n}`, absent until set, a field of zero is "not set"; a file of before it reads as before; a value outside the bounds is ignored with a warning), set by the owner with `POST /work-limits` on the console gate (a write template of its own, the same row as a project's limits: `act: set a person's share of the server`; the body is exactly `steps` and `hours`, whole numbers, steps 0 to 1000 and hours 0 to 24, strictly decoded and re-encoded; the projects socket records the event `work_limits`). **A project's own** are `max_steps` and `max_hours` in its `limits` object (`omitempty`; zero is "the common value"); `POST /projects/{name}/limits` takes the six fields of a container, which leave the two as they are, or all eight, which set them. A run takes the project's own value field by field, else the common one, else the configured one (`limits.claude_worker_max_turns`, `limits.claude_worker_run_max`, built in 300 steps and 3 hours). **It is read at the start of each run that works** (never for a read-only run) and kept for that run, so a change counts from the next run, without a restart; `create_session`, `get_session` and `send_prompt` say the limits of the session's own project, and a job that names more than the console's value is refused with where it is set (Settings, "How long agents work"). The console pages: Settings, "How long agents work" (`/settings/work`, in English and Turkish) and two fields on a project's page; the script `dashboard-worklimits.js` has a cap of its own (2 KiB), outside the D94 sum. `limits.claude_worker_run_max` now allows up to **24h** (it was 8h). **Not decided here:** whether a value above the life of the connector's token, the idle stop of a workspace or a restart of the Bridge in the middle of a long run holds; the run ends as it does for any of them.
- **A project's limits (LIMITS-1, ADR-022 A2 section 5.1):** `memory_mib`, `cpus`, `pids`, `disk_gib` and `max_runs` in the project's registry entry (`limits`, absent until set; a zero field is the template's own value), set by the operator in the console with `POST /projects/{name}/limits` (the gate's twelfth template, on `console.projects_socket`; the body is exactly the five whole numbers; never Chat or MCP). The Bridge checks them as a whole against the ceilings of `workspace.default_template` (`max_memory_mib`, `max_cpus`, `max_pids`, `max_disk_gib` in the template's `limits` object, format 2, each from the template's own value to the code's bound of 32 GiB, 8 CPUs, 4096 processes, 200 GiB; none named: the code's bound) and the host memory sum; a refusal is `400` with `reason` `over_ceiling`, `host_full`, `no_template` or `bad_value` and, where they apply, `field`, `limit` and `need`. They are applied when a project's workspace is **made** (`Record.Limits`, with `MemorySwap = Memory`); the work check (`pinnedWorkBody`) requires the container to carry exactly the recorded values, so a container made before the swap was set is refused `workspace_work_body` until it is re-made. `max_runs` is stored; slice 3 enforces it.
- **Publishing, from the console (PUB-3, ADR-022 A3 section 14, task #2169):** three `POST` templates on `console.projects_socket`, with every check of the S5 write surface and a body of their own, each re-encoded by the gate: `POST /publish/token` (`{"action":"set","value":"<github_pat_…>","expires":"YYYY-MM-DD"}` or `{"action":"clear"}`: the **write-only** form of the publishing token, stored in `publish.credential_file`, a fine-grained token only, an expiry after today and within 366 days; the value is in no answer and no log), `POST /publish/switch` (`{"on":false}`, or `{"on":true}` with `"one_repository":true,"main_ruleset":true` where a harness with a shell may run as the Bridge's own user: both conditions of D156, which the Bridge cannot verify; refused `same_user_unstated` without them) and `POST /projects/{name}/publish` (`{"on":bool}` and, switching on, `"public_ok":true`: the project's own yes to a public repository or one the Bridge cannot read the visibility of). **Both switches are off until a person turns them on** and both are needed (`publish_off`, `publish_project_off`); the state is `publish_switches.json` in `projects.registry_dir` (`0600`, strict, a damaged file is "off"). A fourth, `POST /projects/{name}/publish/forget` (`{"workspace":"main","agent":"a1"}`), removes the Bridge's record of the branch it made for that workspace and agent (`not_recorded` when there was none; the branch on GitHub is not touched). Audit events `publish_token`, `publish_switch`, `project_publish` and `project_publish_forget`, with the closed action `set`, `clear`, `on`, `off` or `forget`; never a value. A Bridge without `publish.enabled` answers `FORBIDDEN publish_disabled`. The project pages carry the **Publishing** card (`dashboard-publish.js`, 8 KiB, its own cap), and `cirak publish forget <project> <workspace> <agent>` does what the card's "Forget this branch" does (run it when nothing is being published; the branch on GitHub is not touched). The answer of `create_session{project}` carries `can_publish` (boolean, always present; true only for a seeded workspace where a publication would not be refused for a reason of the person's or of the credential's), and the refusal words include `publish_public_repository`. `cirak doctor` tells the operator's switch, a missing token and a token that expires within 14 days or has expired.
- **A project's own publishing key (PROJECT-KEY, task #2717, D211):** the common key (`publish.credential_file`, the operator's helper) is the default; a project may choose a key of its own. The choice is one word (`"key":"own"`, absent = common, so nothing changes at an upgrade) in the project's record of `publish_switches.json`; the own key is `project-key-<name>.key` and its record `project-key-<name>.meta` (expiry, the repository it was set for, who, when) in the registry directory: 0600, the file rules of the other credential files, the name made from the registry's own project name and a fixed prefix and suffix (the two suffixes differ, so no project's file is another's record), never from a request. A fine-grained token only, an expiry within a year, as the common key's. One more `POST` template on the projects socket, `/projects/{name}/publish/key` (the thirtieth write template of the gate; row `act: merge`, the owner; audit event `project_publish_key`, action `own`, `common`, `set` or `clear`, never the value): `{"action":"own"}`, `{"action":"common"}`, `{"action":"set","value":"…","expires":"YYYY-MM-DD"}` or `{"action":"clear"}` and nothing else. **Every use of the publishing key goes through `publish.Config.ForProject(project, remote, now)`**: the common key as configured, or, for a project that chose its own, its file and Cirak's own helper `cirak project-credential --dir DIR --project NAME --repo ORG/REPO get` (git's credential helper protocol; it answers only for that one repository on github.com and only while the key is set, recorded, not expired, not for another repository and the file passes the rules of a credential file). A project that chose its own key and has none usable (none, expired, a file the Bridge refuses, set for another repository, a binary or directory that cannot be named safely, a switch record that cannot be read) gets NO key: `publish_no_credential`, never the common one (D211: no silent fall back). The sites: `Publisher.Publish` and `Publisher.Ready` (and with them the visibility reads, the pull request calls and every git of a publication, which take the configuration they are given), `MergeTokenReader` (the merge, and the checks and the lines of a request to merge, which now name the project). A merge setting is bound to the key it was made with (the own key's time, as the common token's); choosing the other key or setting a key again drops it. Removing a project or re-onboarding it: `Switches.ForgetProjectKey` removes the key, its record and the choice and says whether there was a key; a key left behind is bound to its repository and reads as "made for another repository". The agents' deny list names the own key files (and any leftover temp file of one) that exist at the start; a deny rule has no glob, so where a harness with a shell runs as the Bridge's user and `publish.accept_same_user` is not set, `set` is refused (`key_exposed`, nothing written); the start removes leftover temp files (`SweepOwnKeyTemps`). Removing a project (`project remove`) removes its own key, its record and its choice with it and the answer says `key_removed`; registering or onboarding a project under a NEW name first removes a key an earlier project of that name left and says `key_forgotten` (both through `forgetOwnKeyOf`, which needs no publishing switch). `Whys` (PUBLISH-WHY-EARLY) asks the key the project uses, as `Ready` does.
- **A limit changed in place (LIMITS-2, ADR-022 A2 section 5.2, task #2046):** the engine's allowlist gains `POST /containers/cirak-ws-{id}/update` (closed body: `Memory`, `MemorySwap`, `NanoCpus`, `PidsLimit`, whole numbers in the code's bounds) and `GET /containers/cirak-ws-{id}/stats?stream=false&one-shot=true`. A raise is applied to a running workspace at once (after the host memory sum is checked: refused `workspace_host_full`), fewer CPUs or processes too; a lower memory only to a container that is not running, at its next start. The record changes only after the daemon answered. The limits route answers `applied: {now, waiting, failed}`. `cirak-ws` of the dashboard: `GET /projects/{name}` shows the use against the limits.
- **Container uid (CONTAINER-UID, task #1763):** the access lists of a workspace's directories and bound files name the container user's **mapped host uid**, worked out from the daemon's own `/proc/<pid>/uid_map` (the pid from `SO_PEERCRED` of the socket) and the image's numeric user; `cirak-ws` keeps only the search. Closed reason `workspace_uid_map` (code `upstream`) when the map cannot be read or the uid is root, the Bridge's, the daemon's or below 65536. A workspace made before this change is refused and must be made again. ADR-038 "As built (CONTAINER-UID)".
- **Accepted:** a docker configuration that passes the keys, the templates file, the roots' templates, the registry checks, the socket, state_dir against the overlay directory and H1. `serve` then builds the provider over a registry in `state_dir` (`workspaces.json`), the identity `state_dir/bridge-id` (0600, made once, kept), `MaxWorkspaces` from the lifecycle config and the run cap `CIRAK_CLAUDE_RUN_MAX` (15m default). Host stays the default and changes nothing.
- **Claude:** the single-user runner's spawner is a router: a run in `<state_dir>/<id>/work` (or below) goes to that workspace's container; any other path to the host; any other path inside `state_dir` is refused (`workspace_path`). OpenCode in a docker workspace stays refused; secrets, delete and the reap witness stay off. `create_session` makes a workspace since WIRE-1e-2 (below); before it, a templated root answered `FORBIDDEN workspace_create_not_wired`. Review #1518 (task #1523): the state directory is resolved once (a link is never a host path); `docker` is refused with the two-user Claude mode and with `state_dir` `/`; a read-only ingress builds nothing; `bridge-id` is linked into place whole. Task #1556 (reviews #1542, #1553): `state_dir` is also refused when it *resolves* to `/` (a link to `/`), and a router over `/` starts nothing; a stale `.bridge-id.<12 hex>.tmp` that is a second name of the identity (a start that ended between its link and its remove) is removed at the next start and the identity is kept; any other second name is refused. A new identity changes the ID of every lazily made workspace (the ID is derived from it) and orphans the containers that carry the old `cirak.bridge` label, so `bridge-id` is removed by hand only for a file that is bad in itself.

### ADR-038 WIRE-1d (task #1584, D97 item 1): the Claude sessions of a Docker workspace

- **Found and admitted:** one `Discovery` per registered workspace (`internal/claudewire/workspacesessions.go`), rooted at `<state_dir>/<id>/work` and reading only `<state_dir>/<id>/claude`, next to the host discovery; the worker machinery is not used and no allowed root is added at runtime. A session id that two sources answer is refused, not guessed (and is dropped from the listing). An unreadable registry, a malformed entry, or any non-refusal error of a source fails the call closed; a host call with no workspace source set is the host discovery unchanged. `create_session` for a templated root is still refused (WIRE-1e), and a prompt to an admitted workspace session stopped at the argv (DQ-10) until WIRE-1e-2 gave a workspace run the container's argv (D101 item 2, below).
- **History:** the owner test of the transcript tail is relaxed (`TailOptions.AnyOwner`) only for a transcript under `projects/` of a registered workspace's claude directory, because the container user wrote it. The tail is read only when the open descriptor's device and inode equal the admitted chain's last link (`TailOptions.Identity`, review #1595 P2-2: `O_NOFOLLOW` guards the last path component only, and a directory the container owns can be swapped for a link after the recheck), for host and workspace transcripts alike.
- **Cost, for the W7 measurement (review #1595 P3-3):** the discovery is **not cached** and every call (a prompt's admission, a listing, the collision check of `create_session`) reads **every registered workspace**: one `readDir` of its `projects` directory and one `lstat` per project name, each bounded by the discovery budget (200 000 entries and 10 s per workspace). With `max_workspaces` at most 64 that is up to 64 such walks per call. W7 measures it.
- **Open, the maintainer's (not decided here, every path stays fail closed):** (1) one workspace's own failure (a budget exceeded by 100 000 names the container wrote, a `projects` directory replaced by a link) fails the whole call, host sessions included (reviews #1594 and #1595 P2-1); scoping it to that workspace weakens D97's "two sources answer, refuse" rule. (2) A real container writes `projects/-work-...` from its cwd `/work/...`, which the discovery's host-path roots never match (review #1594 P2-2, the `CanonicalRoot` question of #1591, WIRE-1e). (3) An id the host refuses but a workspace answers is admitted from the workspace (review #1594 P3-2).

### ADR-038 WIRE-1e (task #1587), part 1: create_session reaches the workspace ensurer

- `create_session` for Claude Code on a templated root: when the tool has a `WorkspaceSessions` source it checks that the root still is the configured directory and allows create, counts the sessions (a workspace's sessions count under their root: `RootOf`), makes the root's workspace when it is not there (`WorkDir`: a fixed ID per Bridge and root, found in the provider's list before any create) and runs the bootstrap in `<state_dir>/<id>/work[/<subdir>]`, **never in the root's host directory**; the client is told `Directory` as `<root>[/<subdir>]`, never the state directory. A refusal of the provider is told as its closed reason (`workspace_quota`, `workspace_spec_conflict`, ...), a context that ended as a retryable timeout. OpenCode on a templated root answers `workspace_opencode_not_wired`. Input shapes are unchanged; the same key replays, and concurrent creates of one key make one session.
- The ensurer's wait for a root's lock ends with the caller's context (a stuck create holds it for the ensure's timeout at most); the session directory is made component by component inside an `os.Root` of the work directory, group-writable and setgid, and refuses a name that is a link or not a directory.
- Wired in `main` by part 2 (below).

### ADR-038 WIRE-1e-2 (task #1621, D101 items 1 to 3): Claude Code in a Docker workspace end to end

- **Wired:** `serve` gives `create_session` the workspace runtime's ensurer (`lifecycleWiring.setWorkspaces`); a read-only process or the host provider sets nothing, and a templated root then stays `workspace_create_not_wired`. OpenCode on a templated root answers `workspace_opencode_not_wired` (D95 item 3).
- **The Policy (D101 item 1):** a run directory under `<state_dir>/<id>/work` of a **registered** workspace is checked as that workspace's lifecycle root plus the relative path (`security.Policy.AllowsWorkspace`: the root is resolved and checked as any allowed root; the relative part must be clean, with no `.`, `..` or empty component). A directory under `state_dir` that is not a registered workspace's work directory, an unclean one, or a registry that cannot be read is refused; a host directory is the host check unchanged.
- **The argv (D101 item 2):** a run whose directory is a workspace's gets the container variant (`claudecode.BuildContainerArgv` / `BuildContainerCreateArgv` and their pre-exec checks): `HOME` `/home/ws`, the `--resume` transcript only under `/home/ws/.claude/projects/<N>/<uuid>.jsonl` (mapped from the workspace's own `<state_dir>/<id>/claude`), the settings' root under `/work`, the core deny set and `blockReadsOutsideWorkingDirectories`. A host transcript is never given to a container run, a workspace transcript never to a host run, and a run the router cannot map into its container is `FORBIDDEN`. Two-user mode and a worker root never run in a container.
- **CanonicalRoot and discovery (D101 item 3):** the runner takes the container path from the router (`runner.ContainerMapper`) and checks the CLI's reported cwd against `/work[/...]`; a workspace's discovery admits only names of the container form (`-work`, `-work-...`) and resolves them by walking the workspace's host work directory (`claudecode.DiscoveryMount`), for that workspace only.
- **Review P3s (#1614, #1615):** a templated create checks the hourly window and the caps, makes the workspace, and only then takes the one create slot and checks the limits again (a slow workspace no longer holds the create of every other root); the session directory opened is compared by device and inode with the one checked (a name swapped for a relative link inside `work` is refused); `CheckRoot`, the retryable timeout of an ended context and a plain source error that carries no text are pinned.
- **With the lifecycle manager (task #1657, #1647, #1636 P2-1):** the spawner `main` installs once WIRE-1f's manager is on (`lifeSpawner`) forwards `ContainerView` and `Inside` to the router, so it is a `runner.ContainerMapper` and a `runner.ContainerPreflighter`; over a spawner without a mapper it gives no view and calls every path the workspaces'. The runner's host-run guard against a workspace transcript is never skipped: a spawner that routes into containers without a mapper refuses the host run. A prompt to a workspace the lifecycle stopped starts it first (one audited autostart), end to end on the fake daemon. `CheckRoot` is given both spellings of `state_dir`: a directory under it that is no registered workspace's work directory is refused without asking any Policy (P3-1), and a malformed registry entry refuses only its own directory instead of failing host directories (P3-2); an unreadable registry still fails the call. **Accepted (#1615 P3-5, by the desk):** a create refused by the second caps check, after the workspace was made, leaves that lazy, persistent workspace (and its new session directory) behind; the next create of the same root reuses it.
- **A link in `work` (#1648 P3-4):** the relative part below `work` is checked lexically and never resolved on the host. A link planted there is kept out by the discovery's `lstat` walk (a linked component or a linked host directory is refused), by `makeSubdir` for a create (device and inode), and, for a run directory swapped for a link after admission, only by the init check of the CLI's reported cwd against `/work[/...]` in the container; no test swaps it in that window.
- **Scope of the end-to-end tests (#1648 P3-2):** `wse2e_test.go` builds the container argv itself and runs it through the spawner (since task #1657 also the one `main` installs with the lifecycle manager); the `Executor`'s preflight (transcript admission, the init's `CanonicalRoot`) is tested on its own in `runner/container_run_test.go`, and `create_session` in `internal/mcp`.
- **Tested** end to end over the fake daemon (`cmd/cirak/wse2e_test.go`: the real ensurer, provider, router, spawner and wrapper, a fake in-image CLI). **Live** behaviour is the W7 runbook's 3.1 and 3.2. **Open:** D101 item 4 (one workspace's own discovery failure still fails the whole call) is a separate slice.

### ADR-038 W2: the Docker provider (a fake daemon only; the Bridge does not use it yet)

- **The provider** (`internal/workspace/docker`): create, start, stop, status and list over the Engine API (stdlib HTTP over the rootless daemon's Unix socket, API `v1.44`, Docker 25 and later, one constant `workspace.DockerAPIVersion` with the image build, never negotiated (task #1755), no SDK), tested against a **fake daemon**; live behaviour is UNVERIFIED (W7). It **never deletes**: no `DELETE`, no pull, no exec, no kill, and an **allowlist** in the engine refuses every call that is not one of the nine of section 7 before a request exists. `Archive`, `Delete`, `OpenCode` and `ClaudeSpawner` answer `FORBIDDEN provider_not_built` until W3 to W6.
- **Refused before the daemon is used:** a socket that is the rootful one, a link, not a socket, **a root-owned socket**, owned by **the Bridge's own uid**, reachable by others or by anybody but the Bridge's one named access-list entry (`rw-` on the socket, `--x` on its directory, no group, no default list on the socket), or with **any ancestor** that is a link, writable by its group or by others, or owned by neither root nor the socket's owner, or a connection whose peer is not the socket's owner (checked at **every new connection**) (`FORBIDDEN daemon_socket`); a daemon whose Engine API range does not include `v1.44` (`daemon_api_too_old`: Docker 24 and older; `daemon_api_too_new`: its minimum is higher; named from the unversioned `GET /version` after the daemon's 400, task #1755); a daemon that does not report `name=rootless` (`daemon_not_rootless`); an image that is missing (the Bridge never pulls) or that runs as root or as no numeric user (`UPSTREAM_FAILURE workspace_image`); workspace directories that are not exactly as pinned by access lists (W7-ACL, D103): `<state_dir>` and `<id>` 0710 with only `cirak-ws:--x`; `work`, `claude`, `opencode` 0770 with `cirak-ws:rwx` and a default list of the Bridge and `cirak-ws`; no group named, no setgid bit (`workspace_ownership`); a full file system under the watermark, or the cap `max_workspaces` (`workspace_quota`); a corrupt `workspaces.json` (`workspace_unavailable`). **TRIAL-FIX-4 (#3106): a filter that could not ask the daemon behind it says so (`unreachable` in its identity answer) and the Bridge refuses with `daemon_unreachable`, not `daemon_not_rootless`; the state directory's refusal names the entry of its access list that differs and the `setfacl` line that mends it (`setfacl -m u:<daemon uid>:x,g::---`, the group entry empty too).**
- **The container** has exactly the flags of section 7.3 (user, `--cap-drop ALL`, read-only root, `/tmp` tmpfs, pids, memory, CPUs, restart `no`, one internal network, bind mounts only inside `<state_dir>/<id>/`, the secret included, and never from `work/` or `claude/` (D72 item 3): another source is refused) and none of: privileged, host network, ports, devices, added capabilities, a Docker socket mount. **`List` matches only containers with this Bridge's `cirak.bridge` label**; a container with the label that `workspaces.json` does not know, or with an unusable workspace label (reported by its name), is reported as an **orphan** and never deleted; an existing network of a workspace's name is used only if it is internal and this Bridge's own.
- **Startup and `cirak config check`** for `workspace.provider docker` (after the keys, templates and roots): the socket check (and, only with `cirak config check --daemon-socket <path>`, the daemon's Engine API range read by `GET /version` with the provider's socket and peer checks, refused when it does not include `v1.44`; task #1755); `workspace.state_dir` must not equal, contain or lie inside `CIRAK_OVERLAY_DIR`; and a non-host provider is **refused while the OpenCode server runs as the Bridge's own uid** (the H1 check; a server that cannot be seen is not refused). A configuration that passes is still refused: the Bridge does not use a Docker provider yet (W3, W4). The host provider reads none of this.
- Disk (7.6): xfs with project quotas is the bound, else a soft watermark of max(10 GiB, 2 x `disk_gib`) free at `Create` and `Start`; stopping a workspace that outgrows `disk_gib` is W5's and is not built.

### ADR-038 W3: OpenCode per workspace (a fake daemon only; the Bridge does not use it yet)
- On only with an `OpenCodeConfig` and a template that names the `opencode` harness; otherwise the Docker provider is W2.
- **The password** is made at `Create`: 32 random bytes as hex in the file `opencode.password` of `<state_dir>/<id>/`, 0600, the Bridge's, written once and never through a link; it is mounted read-only at `/run/secrets/opencode` and is never an argument, a label, an environment variable, a log, an error text or a record field. `Endpoint.Credential` is the file's path.
- **No port:** the engine refuses any port binding: any create body with a port binding, an exposed port or a publish flag (`PortBindings`, `ExposedPorts`, `PublishAllPorts`, `HostPort`, `HostIp`, any depth, any ASCII case, and every non-ASCII object key, which the daemon's JSON decoding could fold into one), loopback included.
- **one proxy per workspace** (`cirak-px-<id>`, 7.3's flags, its own non-internal egress network `cirak-eg-<id>`, an allow list of exact host names as its only mount, read-only); the harness gets `HTTPS_PROXY` and no other way out. Start order: proxy, harness, the forwarder; Stop: the forwarder, harness, proxy.
- **The way in** is the forwarder: a 0600 Unix socket in the workspace's own 0700 directory, every connection checked with `SO_PEERCRED` (the Bridge's uid only), 64 at once at most. `OpenCode` returns `unix://<socket>` for a running workspace (the daemon is asked) and `workspace_unavailable` for any other; without an `Upstream` it is `provider_not_built`. How the forwarder reaches the container is UNVERIFIED and open (task #1165 DESIGN-QUESTION 1). ADR-038 A3 UP2 (task #1566) builds the mechanism in the provider, off by default: with `ExecRelay` set in the OpenCode or code-server configuration, the `Upstream` is one exec per connection of the in-image wrapper's `relay 4096` (`relay 8080`), refused for a template with no app (D96 item 3), refused with `workspace_relay_busy` past 64 connections of a workspace, `workspace_unavailable` for a stopped container; **nothing in the Bridge sets `ExecRelay`** (pinned by `TestNoProductionCodeSelectsTheExecRelay`), so OpenCode stays `workspace_opencode_not_wired` and code-server `provider_not_built` until W7 shows the daemon's exec behaviour.
- **Routing** (`internal/workspace/ocroute`): a client per endpoint; a session's workspace is the one whose OpenCode listed it, **never from a tool argument**; `session_unknown` and `session_ambiguous` are closed reasons; a stopped workspace is listed from the last snapshot with state `stopped` and is never called natively.
- Everything is tested against a fake daemon and fake OpenCode clients; the live behaviour of the daemon, of the image and of the password file's readability by the daemon user is UNVERIFIED (W7).

### ADR-038 W4: the Claude spawner of a Docker workspace (a fake daemon only; the Bridge does not use it yet)

- **`ClaudeSpawner(id)`** of the Docker provider runs the runner's `Spec` through one exec in the workspace's own container, wrapped by `cirak-ws-run` (`cmd/cirak-ws-run`, ADR-038 U4 (a)): the Spec's environment exactly (only `CLAUDE_CONFIG_DIR` is mapped, to `/home/ws/.claude`), its `Dir` mapped into `/work` (refused outside `<state_dir>/<id>/work`), its argv unchanged after the in-image `claude`, and the run cap enforced in the container. A workspace the registry does not know is `FORBIDDEN workspace_unknown`; a provider without a run cap answers `provider_not_built`.
- **Stop and reap (U4).** Interrupt and terminate reach the child's process group through the wrapper (never a kill). The wrapper's marker is **advisory** (a same-uid child can write the wrapper's stderr and kill it): the exit is known, and the group empty, only when the marker says the group is empty, the daemon says the wrapper ended with code 0, **and** a witness outside the container (`ClaudeReapWitness`) sees nothing of the run left; of these, only the witness is independent (a same-uid child that may trace its parent can force the marker and the exit code, review #1174 N1). The witness is **not built**: until it is, every Docker run ends with the exit unknown and the guard held. The marker speaks of the process group only (a `setsid` descendant is outside it).
- **Sandbox (U6).** Anything but the single-user profile (`--permission-mode default`) starts only after the in-container probe reports an active sandbox; otherwise `FORBIDDEN workspace_sandbox` and nothing runs.
- **Work rights (ADR-038 A8, D119).** A template with `"rights": "work"` lets a session in its workspaces use the file tools and the shell with no tool sandbox; the container is the boundary. The work argv (`claudecode.IsWorkArgv`) starts only when the container's label and the template both say `work` and its inspected body is the pinned one; otherwise `FORBIDDEN workspace_work_off`, `workspace_work_proxy` or `workspace_work_body` and nothing runs. A host run with it is `workspace_work_off`. `get_session`, `create_session` and the audit lines carry `rights`.
- **A container made by another release (WS-UPGRADE slice 1, ADR-038 A15).** A work container that is not the pinned body but is this Bridge's own and differs only in what earlier releases made differently (the parts folder, the `/tmp` options of before D127, the git configuration mount, the swap of rc.22, and the environment of before PACKAGE-MANAGER: neither `COREPACK_NPM_REGISTRY` nor `NODE_USE_ENV_PROXY`, FIX-2785) is refused with `FORBIDDEN workspace_work_old` instead of `workspace_work_body`; it is still a refusal and no exec exists. New containers carry the labels `cirak.body` (revision 3) and `cirak.parts` (the template's pin). **Slice 2 (task #2017):** at the start of a **stopped** work workspace whose template exists, such a container is re-made by the provider (built like a create, swapped in by renames through `cirak-ws-<id>-new` and `-old`; a crash at any step is repaired at the next start; a running workspace, a read workspace and a container somebody else changed are never touched); the audit line is `transition=remake` with the outcome `remade`, `completed`, `rolled_back` or `stray_removed`.
- **The container** gains one mount: `<state_dir>/<id>/claude/settings.json` read-only over `/home/ws/.claude/settings.json` (made by `PinDirs`, 0640, the Bridge's, with exactly `cirak-ws:r--`). The engine's allowlist gains exactly exec create, start and inspect.


### ADR-038 WIRE-1f (task #1588): the lifecycle manager in the running Bridge

- With `workspace.provider docker` the Bridge builds one `wslife.Manager` with the runtime (`cmd/cirak/workspacelife.go`) and runs its `Tick` every minute until shutdown. **Evidence** is the Bridge's own runs: a run is *submitting* from its start request, *running* until its child is reaped, and *unknown for good* (until the Bridge restarts) when its exit status could not be read; an unknown run also counts as a held guard. **Humans** is the provider's `Attached`; **Health** is "the daemon says the container runs and lists its exec instances"; **Audit** is the attempt writer's `workspace_transition` line (one intent line, one result line per transition; a line that cannot be written means the transition does not run).
- **Idle stop:** a running workspace with no run, no unknown run, no attached human (and a daemon that can say so) for `idle_stop_minutes` is stopped. **The template's own `lifecycle.idle_stop_minutes` (format 2, 10 to 1440) is the time of the workspaces made from it (task #2193; before, it was checked and never read); a template that names none, and a workspace whose template is not known, use the lifecycle file's key.** **Restart:** a Claude run in the work directory of a stopped workspace goes through `Manager.Prompt`: the workspace is started (counted against `workspace_start_per_hour`), must pass Health within 60 s, and only then is the child started; a workspace that does not is stopped and its record says `failed`, which is what the console's workspace state shows, and no child is started. A run outside the state directory is the host's, untouched.
- **Stays off (D67 Q2):** the manager is given no `Source`, no `Sessions` and no `Deleter`: nothing is exported, archived, made dormant or deleted. `close` stops the loop and stops no workspace.
- **Limits, said plainly:** the Health check is the daemon's word, not a probe of a process inside the container (DESIGN-QUESTION in the report of #1588). Since WIRE-1e part 2 (#1642) `create_session` makes a session in a workspace; the restart on a prompt has been exercised end to end on the fake daemon only (`TestE2EAPromptToAStoppedWorkspaceStartsItFirst`, `cmd/cirak/wse2e_test.go`), never against a live daemon.

### ADR-038 W5: the workspace lifecycle (fakes only; wired in the Bridge by WIRE-1f above)
- `internal/workspace/wslife` drives a provider: **idle stop** after `idle_stop_minutes` when nothing holds the workspace (no execution `running`, `submitting` or `waiting_for_permission` (an `unknown` execution counts as busy too), no held guard, no **attached human**, readable evidence), **autostart** on a prompt to a stopped workspace (capped by `workspace_start_per_hour`, healthy within 60 s before the prompt is sent, otherwise `UPSTREAM workspace_unavailable` and no prompt), **dormant** after `dormant_after_days` through a verified export, and **wake** by hand. A prompt to a dormant workspace is `FORBIDDEN` with the reason `workspace_dormant`.
- An **attached human** is an exec instance the runner did not start (`Provider.Attached`, container inspect); a daemon that cannot list them is unreliable and nothing is stopped.
- **Export:** `<artifact_dir>/<id>/<UTC timestamp>/`, 0700, with `manifest.json` (every file's size and SHA-256 and a `not_kept` list: ignored files, stashes with their count, the reflog, local git configuration and hooks, caches and build outputs); the receipt is the manifest's SHA-256; bounded by `artifact_max_bytes` (over the bound: the workspace stays stopped); it re-verifies before the sessions are archived. A workspace with stashes is never a delete candidate; it is reported.
- **Failures (review #1179):** a failed health check stops the compute before the record says failed (`health_failed_compute_up`, `record_failed`, `health_failed`); a dormant attempt that fails after a verified export leaves one pending export that the next attempt reuses, **until the workspace is started again or its record changes (a pending export is never reused after a start the manager makes or a change its record shows; a start behind the manager's back on the daemon with the record untouched is not seen, DESIGN-QUESTION 13)**; a failed recheck of a workspace in use stops nothing (`health_failed_busy`); the artifact directory and the exports are owned by the Bridge. **Wiring rule:** every execution start on a workspace must go through `Manager.Prompt` (or hold the same per-workspace lock).
- **Audit:** one intent line (fail closed) and one outcome line per transition, through the attempt writer's `workspace_transition` tool, with closed reasons only.
- **Audit of a project binding (ADR-022 A1 WP1):** the first `create_session` on `<projects.clone_root>/<name>` writes one `workspace_bind` line before the workspace is made, with `project` (the registry name), `template` and `origin` (`chat`); never a path, a URL or a value. A failure to write it refuses the bind. The `create_session` line of such a root carries `project`. Closed refusals: `project_name`, `project_unknown`, `project_state`, `project_remote`, `project_remote_changed`, `project_clone_root`, `project_root_unsafe`, `root_replaced`, `project_root`, `project_not_live`, `project_unavailable`, `workspace_not_bound`.
- The lifecycle **never deletes**: the dormant container stays stopped (removal is W6); `Candidates` only reports. The evidence, session and health sources and the export's real source are interfaces without a production adapter; the live behaviour of the daemon's exec listing is UNVERIFIED (W7).

### ADR-038 W6: delete of a provider-created workspace (default off; a fake daemon only; the Bridge does not use it yet)
- **Default off:** without `docker.Config.Delete` (and, in `wslife`, without a `Deleter`) a delete answers `FORBIDDEN` with the reason `workspace_delete_off` and sends and removes nothing; the timed delete also needs `delete_after_days`. **The lifecycle never deletes a host workspace** (`FORBIDDEN host_workspace`), and there is no path from the assistant or a worker: no MCP tool names a workspace delete and the packages that serve them do not depend on the workspace stack, directly or through any other package (`go list -deps` for linux and darwin, with and without `live`; a test pins both; a function value handed over by `cmd/cirak` is not seen, no wiring exists).
- **Receipt:** only the record's own dormant export (`Receipt.Ref`, `<timestamp>:<manifest SHA-256>`) of this workspace (`workspace_receipt`); the export **re-verifies at delete time** (hashes, sizes, modes, owner: `workspace_export_unverified`); stashes block (`workspace_has_stashes`); only a dormant workspace with no running container (`workspace_not_dormant`); the Manager also needs every session archived and no busy evidence.
- **Removal:** the proxy and harness containers, the egress and workspace networks (`DELETE`, no query, a workspace's own names only), then `<state_dir>/<id>`; a 404 is not an error (a half-done delete is repeated); failures are `workspace_unavailable` and `workspace_storage`; the record becomes a `deleted` tombstone that takes no slot. In every case the export is never deleted, and it may not lie in or around the state directory.
- **Audit:** one intent line (fail closed), one outcome line, one `refused` line per refused explicit delete, closed reasons only. Live behaviour (and removing a container's files from the host) is UNVERIFIED (W7).
### ADR-024 S3: `reply_permission` (reject only, against a fake native; registered only when configured)

`reply_permission {execution_id, permission_id, decision, supersedes?}` ->
`{execution_id, permission_id, decision, outcome: "replied", attempt_id, attempt, decided_by:
"chat_client", human_verified: false}`. The input schema has no other property
(`additionalProperties: false`): `permission_id` matches `^per[A-Za-z0-9_-]{1,125}$`, `decision` is
`reject` or `allow_once` (never `always`), `supersedes` matches `^[A-Za-z0-9_-]{22}$` and is the only
optional field. A `message`, `reply`, `session_id` or any other field is rejected before the handler
runs. The tool carries the annotations `readOnlyHint: false`, `destructiveHint: true` (untrusted
hints, never authority). The decision is made by the Chat model, or by a human only if claude.ai's
per-call approval is configured: the server cannot verify which, and says so in every result.

- **The error object** gains three additive optional fields used only by this tool: `attempt_id` and
  `attempt` (only on `UNKNOWN_OUTCOME`, so the caller always has the value to quote in `supersedes`)
  and `reason`, a closed enum: `not_verified`, `unrecognized_kind`, `allow_once_disabled`,
  `policy_tool`, `policy_pattern`, `policy_scope`, `policy_rate`, `attempt_in_flight`,
  `already_replied`, `nothing_to_supersede`, `supersedes_mismatch`, `supersede_limit`,
  `supersede_allow_once_not_offered`, `resolved_elsewhere_or_dropped`, `audit_unavailable`,
  `native_rejected_id`. `reason` never replaces `code`; no error carries native text.
- **Order of checks** (ADR-024 4.2; every refusal before the attempt record makes no native write):
  `CIRAK_READ_ONLY` `FORBIDDEN` (the tool is in `mutating()`; nothing is read natively);
  `allow_once` `FORBIDDEN`/`allow_once_disabled` (reject_only: configuration and input only, zero
  native calls, before the execution is even looked up); a Claude Code execution `INVALID_INPUT`;
  the execution exists and its session is authorized (the ACL read of `GET /session/:id` is the only
  native call so far); the execution is `waiting_for_permission` with the guard held by this
  execution, else `NOT_FOUND`/`resolved_elsewhere_or_dropped`; the in-memory record rules below (no
  permission read); then, under the run's own token (so it cannot interleave with a prompt, an
  interrupt, a reconcile probe or an ADR-020 release), a **fresh** permission-observer re-read of
  the session with its own directory routing: request absent or resolved `NOT_FOUND`/
  `resolved_elsewhere_or_dropped`; a request of another session, `unattributed`, `conflicting`,
  tool-less, verified for another execution, duplicated or outside the closed charsets `FORBIDDEN`/
  `not_verified`; observer unavailable `UPSTREAM_FAILURE`, timed out `UPSTREAM_TIMEOUT`; the
  workspace identity re-check; then the **attempt record** and only if it was written, the one native
  write `POST /permission/:requestID/reply` with `{reply: "reject"}` and no message.
- **Attempt record failure:** the writer (`internal/audit`, the one process-wide latch) reports
  failure, there are zero native writes and the call returns `UPSTREAM_FAILURE`/`audit_unavailable`
  (`retryable: true`); the record is `refused`. A failed superseding attempt record restores the
  earlier `unknown` attempt (it never reopens a fresh first attempt).
- **Record** (memory-only, keyed by `(execution_id, permission_id)`; empty after a restart): `replied`
  same decision returns the recorded result and sends nothing; `replied` other decision
  `IDEMPOTENCY_CONFLICT`; `unknown` or `in_flight` returns the recorded `UNKNOWN_OUTCOME` with its
  `attempt_id` and `attempt` and sends nothing; `refused` is re-evaluated. A native 404 is
  `NOT_FOUND`/`resolved_elsewhere_or_dropped` (record `refused`), a native 400 `UPSTREAM_FAILURE`/
  `native_rejected_id` (record `refused`), anything else (timeout, lost response, 5xx) is
  `UNKNOWN_OUTCOME` (`retryable: false`) and is never resent.
- **`supersedes`** is honored only from state `unknown`: `in_flight` `SESSION_BUSY`/`attempt_in_flight`
  (retryable); `replied` `IDEMPOTENCY_CONFLICT`/`already_replied`; `refused` or no record
  `INVALID_INPUT`/`nothing_to_supersede`; a value that is not the record's `attempt_id`
  `INVALID_INPUT`/`supersedes_mismatch`; a second supersede `FORBIDDEN`/`supersede_limit`; an
  `allow_once` record `FORBIDDEN`/`supersede_allow_once_not_offered`; another decision
  `INVALID_INPUT`. None makes a permission read or a native write. An accepted supersede re-reads,
  requires the request still pending, and is attempt 2 under a new `attempt_id` with
  `supersedes=<attempt_id>` in its attempt line (D15 Q8: one explicit superseding `reject`).
- **Attempt line** (`event=permission_reply phase=attempt`, AUDIT-01 shape, allowlisted closed-shape
  fields only; no new record type): `tool, attempt, attempt_id, supersedes?, decision, process_start,
  permission_id, execution_id, session_id, native_tool, kind, scope_digest, pattern_count,
  policy_mode=reject_only, policy_rule=reject_allowed, principal, decided_by=chat_client,
  human_verified=false`. The `phase=result` and `phase=refused` lines are slice S5; the generic
  AUDIT-01 writer writes no line for this tool.
- **Registration (superseded by S5, below):** in S3 the tool was registered only when the server had
  a `PermissionRelay` configuration and nothing in `cmd/cirak` set it. S5 sets it by default.
- **ADR-024 S1 changes in this slice:** `get_session` reports a measured `pending_permission_count`
  of `0` while the state is `waiting_for_permission` (it stays absent when the permission read failed
  or the state is not waiting); a `resolved_externally` tombstone of an execution no longer hides its
  one pending request from `pending_permission` (uncertain entries still do); the permission-source
  call has a deadline of its own.

### ADR-024 S5: `reply_permission` audit lines, production replier, default registration

- **Registration (D15 Q3).** `cmd/cirak` registers `reply_permission` in `reject_only` by default: a
  deployed Bridge now lists **twelve** tools (eleven plus this one; thirteen with `create_session`; ADR-034 S1 later adds `wait_execution`: thirteen and fourteen).
  `CIRAK_PERMISSION_RELAY` is the switch: unset or `reject_only` registers it, `off` keeps the
  eleven-tool surface, `policy` and any other value refuse startup (policy mode, ADR-024 S2/S4, is
  not started: D15 Q1). The name and its values are a maintainer proposal (ADR-024 section 5 names
  the variable and the three values).
- **Production replier.** `opencode.Client.ReplyPermission`: `POST /permission/:requestID/reply` with
  the body `{"reply":"reject"}` and nothing else, in the session's directory (`?directory=`). It
  accepts only `reject` (never once or always) and only well-formed ids and an absolute directory;
  a refused call makes no request. The result of the HTTP call is classified by the manager: 404
  `NOT_FOUND`/`resolved_elsewhere_or_dropped`, 400 `UPSTREAM_FAILURE`/`native_rejected_id`, every
  other status (401, 403, 429 and 5xx included), a timeout or a lost response `UNKNOWN_OUTCOME`.
- **No production permission source yet (superseded by S6, below).** The fresh re-read of ADR-024 4.2 step 5 needs a
  `PermissionSource`, which needs a `PermissionObservationAuthority` built from the manager's
  submitted-run view; that is a slice of its own. Until it exists a deployed Bridge registers the
  tool but every call fails closed with `UPSTREAM_FAILURE` before any attempt line and any native
  write, and `pending_permission` stays count-only.
- **Audit lines (ADR-024 section 6).** One closed-shape `event=permission_reply` line per phase on
  every return path, written by `internal/audit` through the process-wide failure-reporting writer
  (same journal, lock and tee as every AUDIT-01 line; no new record type; no other tool's line
  changed): `phase=attempt` before the native write (its failure blocks the write); `phase=result`
  after it for a definite outcome or `UNKNOWN_OUTCOME` (`outcome` is `replied`, `not_found`,
  `native_rejected_id` or `unknown_outcome`, with `accepted` and, when not accepted, `error_code`
  and `reason`); `phase=refused` for every other return that sent nothing (read-only denial,
  `allow_once_disabled`, an unknown or Claude execution, a refused authorization, every closed
  refusal reason, an input the SDK rejected, the replay of a recorded `UNKNOWN_OUTCOME`) with
  `outcome=refused`, `accepted=false`, `error_code`, `reason`. A replay of a recorded success writes
  a `phase=result` line with `outcome=replay`. Every line carries `decided_by=chat_client` and
  `human_verified=false`. The values of a refused line come from the call's input reduced to their
  closed shapes (a malformed id, a free-text reason or an unknown error code never reaches the
  journal); a refused line carries no native request description and no attempt of its own.
  `policy_mode=reject_only`; `policy_rule=reject_allowed` on an attempt, `allow_once_disabled` on
  that refusal. The generic AUDIT-01 writer still writes nothing for this tool. The `kind` field has
  the shape the Bridge accepts from the observer, `[A-Za-z0-9_.:-]{1,64}` (the same closed charset as
  `native_tool`); a kind outside it is refused as `not_verified` before any attempt line. The result
  and refused/replay lines are written on a context that outlives the caller's, with a 5 s bound of
  their own (pinned by tests that cancel the caller after the native write).
- **Latch and a failed result line (step 9).** After any failed audit write every later
  `reply_permission` call is refused with `UPSTREAM_FAILURE`/`audit_unavailable` (`retryable: true`)
  before any native call, replays that would send nothing included (S5 design of review #197; the
  latch is process-wide and recovers only with a restart). A `phase=result` line that cannot be
  written after the native write leaves the real outcome and the record as they are, is logged
  loudly and latches the writer.
- **Bound.** The attempt write honours the call's context (review #277 P3-2): a journal that does not
  return before the 5 s bound latches the writer and the call refuses; a canceled caller refuses the
  call without latching. The line may still reach the journal later (an attempt line without a
  native write, never the reverse). Result and refused lines are written on a context that outlives
  the caller's, with their own 5 s bound.
- **Hardening of the S3 reviews.** A replier that panics settles the record to `unknown` and the call
  returns `UNKNOWN_OUTCOME` with its `attempt_id` (an explicit supersede then works); the id bounds
  agree (`permission_id` up to 128 characters, session id up to 256, in the tool, the manager and
  the audit field); waiting for a slot or the run token past the deadline is a retryable
  `UPSTREAM_TIMEOUT`; the manager refuses `allow_once` before any native read; the workspace identity
  re-check before the write refuses a replaced workspace (`FORBIDDEN`) and a filesystem timeout
  (`UPSTREAM_TIMEOUT`, retryable) with no native write and no attempt line.

### ADR-024 S6: production `PermissionSource`, `pending_permission`, runbook

`cmd/cirak` now installs the production `PermissionSource` together with the replier and the attempt
writer when `CIRAK_PERMISSION_RELAY` is unset or `reject_only` (mode `off` installs nothing).
`allow_once` stays unregistered and refused (`FORBIDDEN`/`allow_once_disabled`, zero native calls):
the decision is D12 exception (b), the policy mode is D15 Q1 (off).

- **The source** (`internal/execution/permissionsource.go`): for every call a **fresh**
  `PermissionObserver` of the session and one bounded `Snapshot` (the observer's own 5 s bound for the
  whole call, inside the manager's read deadline); nothing is cached, so the view behind a reply and
  the view behind `pending_permission` are each a new native read through the session's own directory.
  Attribution is only the observer's. The observer's trusted authority is taken from the manager's own
  runs: the scope (session, the directory the run was accepted in, endpoint, native version `1.19.4`,
  principal `bridge`, policy revision `1`, opaque directory references) from the run that holds the
  session guard (a session nobody runs has no scope), and the executions (execution ID, the
  Bridge-chosen user message ID, submission attempted) from the manager's submitted runs of that
  session. No value comes from a native payload or from model text.
- **Native incarnation evidence (ADR-024 A1 S7, D21): off by default.** The observer verifies a request
  only when the scope carries an epoch, and `docs/P2_PERM_CORE_02_OBSERVATION.md` forbids fabricating
  one. `CIRAK_PERMISSION_INCARNATION` (`off`, the default and when unset; `observed`; anything else is a
  startup error) decides. With `off`, or with `CIRAK_PERMISSION_RELAY=off`, there is no source: on a
  deployed Bridge every request stays `unattributed`, `pending_permission` is count-only
  (`pending_permission_count`) and `reply_permission` refuses with `FORBIDDEN`/`not_verified`, with no
  native write and no attempt line. With `observed` (and `reject_only`) the Bridge subscribes once to
  OpenCode's `GET /global/event` and keeps a **Bridge-observed continuity epoch**: a random 128-bit token
  it generates itself, replaced at every (re)connection, on any `server.instance.disposed`, on
  `global.disposed` (and on any event type containing "dispos"), on stream end or error, on an event it
  cannot decode and when no event has been seen for 25 s; it is **armed** only after the first
  `server.heartbeat` of a connection (the hello does not arm). A run records the epoch armed when it was
  admitted; the scope carries an epoch only while it is armed and equal to the run's, and a view that ends
  under another epoch attributes nothing (`unattributed`, reason `epoch_changed`). So a run admitted
  before a dispose, a reload, a reconnect or a gap, or while the epoch was not armed, can never be
  verified (the human answers natively). The epoch is **continuity of observation, not native identity**
  (D21 Q1) and only ADDS a condition: every check of ADR-024 4.2 and ADR-018 section 5 still has to hold,
  replies stay reject-only, `allow_once` stays refused with zero native calls. Windows that remain:
  event latency (milliseconds) and a silent drop (up to about 25 s) between a native replacement and the
  Bridge noticing it. The seam is unchanged: `execution.NativeIncarnation`
  (`PermissionSourceConfig.Incarnation` and `Manager.SetIncarnation`, installed together by
  `cmd/cirak`); an unarmed source returns `("", nil)`. Not run against a live OpenCode (UNVERIFIED).
- **`pending_permission`** (on `get_execution_status` and `get_execution_result`, only while the state
  is `waiting_for_permission`, only for the one request verified for **this** execution):
  `{permission_id, call_id, message_id, tool, kind, pattern_count, scope_digest, attribution:
  "verified"}`. No pattern, no metadata and no native text; every field has a closed charset and an
  entry outside it is not exposed. `pending_permission_count` (an integer, on `get_session` and the
  two execution tools) counts this session's pending requests, attributed or not.
- **Error codes of `reply_permission`** (the closed set; `reason` is the enum of S3): `INVALID_INPUT`
  (input, `nothing_to_supersede`, `supersedes_mismatch`), `FORBIDDEN` (`CIRAK_READ_ONLY`,
  `allow_once_disabled`, `not_verified`, `supersede_limit`, `supersede_allow_once_not_offered`,
  `unrecognized_kind`), `NOT_FOUND` (`resolved_elsewhere_or_dropped`), `SESSION_BUSY`
  (`attempt_in_flight`), `IDEMPOTENCY_CONFLICT` (`already_replied`, another decision),
  `UPSTREAM_FAILURE` (observer unavailable, `native_rejected_id`, `audit_unavailable`),
  `UPSTREAM_TIMEOUT` (the read or a wait exceeded its bound; retryable), `UNKNOWN_OUTCOME` (the native
  write may or may not have happened; never resent; carries `attempt_id` and `attempt`).
  A view made uncertain by a conflicting entry (for example an assistant message of another
  workspace) is `UPSTREAM_FAILURE` without a reason: the whole view fails closed.
- **Audit fields.** Every `event=permission_reply` line (`phase=attempt`, `result`, `refused`) carries
  `decided_by=chat_client` and `human_verified=false`; the same two values are in the tool result.
  They say that the decision was made through the Chat client and that the server cannot tell whether
  a human approved the call; they are never an authorization input. Operator procedure and the live
  check: `docs/deploy/PERMISSION_RELAY_RUNBOOK.md`.

### ADR-023 dashboard (read-only; disabled by default)

The Bridge can serve a local, read-only dashboard (ADR-023). It is **off** unless exactly one of
`CIRAK_DASHBOARD_SOCKET` or `CIRAK_DASHBOARD_ADDR` is set (setting both is a startup error). It has no
write route, no SSE and no mutating call; every route answers only `GET` and `HEAD`. Operator setup and the
SSH forwarding recipe: `docs/deploy/DASHBOARD.md`.

| Variable | Meaning |
|---|---|
| `CIRAK_DASHBOARD_SOCKET` | Path of a unix socket in a `0700` directory owned by the service user (the recommended transport, D17 Q1). |
| `CIRAK_DASHBOARD_ADDR` | `host:port` where host is exactly `127.0.0.1` or `::1`; any other address is a startup error. Requests need a `Host` of `localhost`, `127.0.0.1` or `[::1]`. |
| `CIRAK_DASHBOARD_REDACT_EXTRA` | **Slice-5a proposal name** (the ADR names none): a JSON array of at most 16 RE2 patterns of 1 to 256 bytes, additive to the shipped redaction list (always on). An invalid value is a startup error and is never logged. |
| `CIRAK_CONSOLE_AGENT_WORKSPACES` (`console.agent_workspaces`) | D78: a JSON array of `{"path","label","project","harness"}` objects (strict: no unknown field, at most 16, absolute clean unique paths under a lifecycle root, label 1 to 40 printable characters). The console lists sessions whose directory equals a path exactly in an "Agents" section, apart from Repositories. Unset: nothing changes. |
| `CIRAK_CONSOLE_CODE_URL` (`console.code_url`) | ADR-031 S5: the code-server address of the "Open in VS Code" deep link, `https://<host>` only (no userinfo, port, path, query or fragment). Set together with `console.code_hosts`; an invalid pair is a `config check`/`doctor` refusal and a startup error. Operator runbook: `docs/deploy/CONSOLE.md`. |
| `CIRAK_CONSOLE_CODE_HOSTS` (`console.code_hosts`) | ADR-031 S5: comma-separated lower-case DNS names; the host of `console.code_url` must be byte-equal to one. The deep link is built only from a listed session's admitted root, percent-encoded; the session page then also shows the terminal commands as text. |
| ADR-037 S1 (the OpenCode session link) | With the deep link configured, the session page of an **OpenCode** session links `https://<code host>/?folder=<root>&harness=opencode&session=opencode%3Ases_<id>`: the admitted folder, the harness and the qualified ID, built from the listed row only, and nothing else (no secret, path or command). (ADR-037 S2: a Claude session's link is built the same way, see the next row.) The first-party "Cirak attach" extension (`extension/cirak-attach`, built to a pinned `.vsix` outside the default Go build, hash in `PINNED.json`) reads the console list over GET, attaches only an idle, unheld session after an in-extension confirmation (`opencode attach <url> --session <id>`, closed argv, password through the environment only) and shows the console detail with take-over instructions for a busy one; it never interrupts or releases. See ADR-037 "As built". |
| ADR-037 S2 (the Claude Code session link and the single-writer word) | The session page of a **Claude Code** session links `https://<code host>/?folder=<root>&harness=claudecode&session=claudecode%3A<uuid>` (the canonical lower-case uuid only; the harness and the id shape must agree), from the listed row only. The session detail JSON of a Claude session (`GET /api/state/session/claudecode/<uuid>`) carries `human_holder`: `none`, `found` or `unknown` (any other word reads `unknown`), the answer of the ADR-035 section 4 S3 process scan of the session's own directory (read-only, kept 3 s per session); it is omitted for an OpenCode session, for a Bridge without the scan capability, and from the list. `none` only after a completed scan that found no interactive claude of the service user in the directory, below it or around it. **D74:** in `single_user` mode the scan also matches by session id (a claude of the service user whose command line resumes the uuid: the value of `--resume`, `-r` or `--session-id`, or `--resume=<uuid>` / `--session-id=<uuid>`, read to its end; ADR-035 S3a), so a single_user Bridge without the worker profile answers `none` or `found` too; the two-user mode answers `unknown`. With `found` the JSON also carries `human_holder_pids` (at most 8, sorted), and every answer `human_holder_label`, the verdict the console detail page shows (`single writer: … `; an unknown scan reads `unknown (scan did not finish)`, never busy). The extension attaches (`claude --resume <uuid>`, closed argv, cwd = the listed directory, `CLAUDE_CONFIG_DIR` only from its own setting) only for an idle, unheld session with `none`, after the confirmation and a repeat of both checks; otherwise it opens the console detail with take-over instructions (close the other claude by hand) and never ends a process. Live behaviour is UNVERIFIED. |
| ADR-037 S3 (busy sessions: watch-only, a bounded wait, take-over text) | **D71 (DQ-B, DQ-C):** the wait is offered only when waiting can make the session attachable: an unknown state or an unknown scan word offers **only "Open the session detail"**, and a wait that reaches one ends there with nothing opened; the wait runs under a **cancellable progress indicator** ("check i of 60", about how many minutes are left), and **Cancel** stops it at once (no further request, nothing opened or asked). The attach extension never opens a writer terminal for a busy session (a running or submitting execution, a held guard, a pending permission, an unknown outcome, a `waiting_for_input` question, and for Claude a holder or an unknown scan word). It shows the take-over text (`interrupt_execution` for a running run, `reply_permission` or `interrupt_execution` for a pending permission, **only** `cirak admin release-guard ... --ticket` for an unknown session, an answer in the asking claude's own terminal for `waiting_for_input`) and offers two choices: the console detail page, or **a wait**: GET reads of `/api/state` (and a Claude session's detail) every 5 s, at most 60 times. Only when the decision becomes attach does it ask for the writer confirmation and re-check once more before the terminal opens; a console that cannot be read, a changed directory or the bound ends the wait with nothing opened. No dependency of the extension can interrupt, release or answer. Live behaviour is UNVERIFIED. |
| ADR-037 ATTACH-V2 (D72 items 1 and 2: the folder session picker and the dashboard socket) | When the extension activates in a **trusted** workspace (`onStartupFinished`; never in Restricted Mode), it reads the console list once (GET `/api/state`) and keeps the sessions whose listed `root` is byte-equal to an open folder, not archived, with a supported harness and id shape. Exactly one attachable session is offered in a notification (`Attach to <harness>:<id>`), several in a quick pick, a busy one only is watch-only as in S3, none shows nothing; whatever is chosen goes through the same writer confirmation and re-check as a pasted link. The console is read from **exactly one** of `cirakAttach.consoleUrl` (a loopback `dashboard.addr`) and `cirakAttach.consoleSocket` (`dashboard.socket`): the socket and its directory are checked with `lstat` before every connection (this user, socket `0600`, directory `0700`, no link); only `/api/state` and a Claude session's detail are read, GET only, at most 4 MiB and 5 s, status 200. Over the socket no console page is offered (the extension knows no console address). `cirak console install-extension --print-settings` prints `cirakAttach.consoleSocket` from `dashboard.socket` (absolute and clean only). Live behaviour is UNVERIFIED. |
| `CIRAK_DOCTOR_ACKNOWLEDGE` (`doctor.acknowledge`) | ADR-032 S1 (D54 Q5): comma-separated closed tokens; the first slice knows only `shared_account`. `doctor` then prints `acknowledged: shared_account (this account holds <paths>; the Claude read tools could reach them)` instead of counting that warning; every other warning and every refusal still count, and `doctor --no-ack` prints the raw warning with the acknowledgement state. An unknown token is a `config check`/`doctor` refusal. Not a security control. |
| `CIRAK_ROLE` (`server.role`) | ADR-042 A2 N0 (task #2496), guarded: `main` (the default; no key means today's Cirak, byte for byte) or `node`. In the node role the start and `cirak config check` refuse every key of the main form (all but `server.role`, `node.*`, `workspace.provider`, `workspace.docker.host`, `workspace.state_dir`, `doctor.acknowledge`), naming the first; nothing of the Bridge starts: no token, no listener, no lock, no socket, no `/mcp`, no console, no login. Any other value is refused |
| `CIRAK_NODE_LISTEN` (`node.listen`) | ADR-042 A2 N1, guarded: the node page's IP address and port, default `127.0.0.1:8080`. Outside a container only loopback is accepted; in a container any IP address (the run line publishes `127.0.0.1:<port>:<port>`); a name is never accepted. The page serves only a request whose `Host` is `localhost`, `127.0.0.1` or `[::1]` (any port), every other host gets a fixed 421 page and at most one audit line a minute |
| `CIRAK_NODE_STATE_DIR` (`node.state_dir`) | ADR-042 A2 N2, guarded, absolute and clean: a 0700 directory with `password.json` (the password's PBKDF2-HMAC-SHA-256 hash, at least 600000 rounds: a stored count below is refused; 0600) and `setup-code` (0600), both kept by `internal/passauth`, the same package as the console's password sign-in (D191). Default `~/.local/state/cirak/node`, or `/var/lib/cirak-node` in a container. A looser file or directory, or a link, is refused. `cirak node code` prints the setup code; `cirak node password reset` deletes the password, ends every session and makes a new code (files only, never blocked by the lockout) |
| `CIRAK_MACHINES_LISTEN` (`machines.listen`) | ADR-042 M1.1 (task #2240), guarded: a loopback IP literal and a port (`127.0.0.1:9443`, `[::1]:9443`); a name, `0.0.0.0`, `::` or any other address is refused at start and by `cirak config check`. Unset (with `machines.registry_file` unset): nothing is opened and the Bridge is as it was. Opened by no read-only process. This release has no TLS: the listener is loopback only, and a joined machine's `hello` never leaves the computer |
| `CIRAK_MACHINES_REGISTRY_FILE` (`machines.registry_file`) | ADR-042 M1.1 (task #2240), guarded, absolute path: the file of the machines the listener lets in (`{"machines":[{"id","name","public_key","owner"}]}`, at most 16, Ed25519 keys in hex, `owner` only `default`). Held to the private-file rule of `projects.CheckCredentialFile` (regular, the service user's, `0600`, one link, private directories above). Without the three pairing keys there is no pairing: the owner writes this file; with them the registry file is made by the start and written by the owner's approval (M1.2b) |
| `CIRAK_MACHINES_SERVER_KEY_FILE` (`machines.server_key_file`) | ADR-042 M1.2b (task #2300), guarded, absolute path, shown as set/unset: the server's Ed25519 key (64 hex digits) whose fingerprint the join command carries. A private file of the service user (`0600`, one link, private directories above); made by the start when it does not exist, never overwritten, never by `cirak config check`. Set together with `machines.host` and `machines.pair_socket` or not at all |
| `CIRAK_MACHINES_HOST` (`machines.host`) | ADR-042 M1.2b (task #2300), guarded: the name (and port, if it has one) that the join command carries and that a joining machine puts in its `Host` header, e.g. `nodes.nevzatcirak.com` (D163: a value, not a fixed name). Letters, digits, dots, dashes, colons and brackets; no scheme, no path. Its use is on the loopback listener only in this release |
| `CIRAK_MACHINES_PAIR_SOCKET` (`machines.pair_socket`) | ADR-042 M1.2b (task #2300), guarded, absolute path: the Unix socket (the service user's, `0600`, in a private directory: `admin.Listen`'s checks) that serves the owner's six closed calls (`code`, `pending`, `approve`, `deny`, `revoke`, `cancel`) and that `cirak machine code|pending|approve|deny|revoke|cancel` use. It is not the path of **any other socket key** of the schema (the admin, dashboard, console and every write socket: refused at the start and by `cirak config check`, which refuses any two socket keys on one path; only `console.socket` may equal `dashboard.socket`). A read-only process opens none. Off: no pairing route exists |
| `CIRAK_PROJECTS_REMOTE_ALLOW` (`projects.remote_allow`) | ADR-033 S1: comma-separated lower-case GitHub **organisation** names (at most 32), never a URL; the organisation of every remote must be in it. Setting any `projects.*` key requires this, `projects.clone_root` and `projects.registry_dir` together (a partial set is a startup and `config check` refusal). |
| `CIRAK_PROJECTS_CLONE_ROOT` (`projects.clone_root`) | ADR-033 S1: absolute, clean directory the clones live under (`<clone_root>/<name>`). **S2:** it must also be a lifecycle root with the mode `onboard` (`CIRAK_LIFECYCLE_CONFIG`) for `onboard_repository` to be registered; it is Lstat-ed and owner-checked at start (a real directory owned by the service user, not group- or other-writable, no symlink and no group- or other-writable component above it). |
| `CIRAK_PROJECTS_REGISTRY_DIR` (`projects.registry_dir`) | ADR-033 S1 (a design gap of the ADR, which names no location, flagged for the maintainer): absolute directory, mode `0700`, owned by the service user, holding the registry file `projects.json`. |
| `CIRAK_PROJECTS_DEFAULT_HARNESSES` (`projects.default_harnesses`) | ADR-033 S1: comma-separated subset of `opencode`, `claudecode` applied to a project registered without a list (default `opencode`). |
| `CIRAK_PROJECTS_CREDENTIAL_FILE` (`projects.credential_file`) | ADR-033 S1: a **reference** to the read-only token file (a secret reference: shown only as set or unset). **Cirak never opens it** (a test pins that the checking code has no open or read call): it is Lstat-ed at start (a regular, single-link file owned by the service user, mode `0600`, under ancestors that are not group- or other-writable), only the credential helper git runs reads it, and **S2 adds it to the Claude deny list explicitly** (the file, not its directory). Set without a helper, clones are anonymous and `config check` warns. |
| `CIRAK_PROJECTS_MAX_PROJECTS` (`projects.max_projects`) | ADR-033 S1: 1 to 500 (default 50); `Add` refuses at the cap and a registry file over it loads with a warning. |
| `CIRAK_PROJECTS_ONBOARD_PER_HOUR` (`projects.onboard_per_hour`) | ADR-033 S1: 1 to 100 (default 10); enforced by S2 over a rolling hour, in memory (a restart forgets it), parallel requests included: the next clone is `SESSION_LIMIT` (retryable). |
| `CIRAK_PROJECTS_CREDENTIAL_HELPER` (`projects.credential_helper`) | ADR-033 S2: absolute path of the credential helper git runs for `https://github.com/<org>` (the helper protocol: the token never enters argv, the environment, the URL or `.git/config`). git runs the value **through the shell**, so the path is confined at config load to `[A-Za-z0-9/._-]` (a space or any metacharacter refuses to start); the file must be a regular, executable file owned by the service user, not group- or other-writable. It needs `projects.credential_file`, and an onboard lifecycle root. Unset: an anonymous clone (public repositories). |
| `CIRAK_PROJECTS_CLONE_MAX_BYTES` (`projects.clone_max_bytes`) | ADR-033 S2: 1 MiB to 100 GiB (default 2 GiB); the destination is measured while git runs and the clone is aborted past it. |
| `CIRAK_PROJECTS_CLONE_TIMEOUT_S` (`projects.clone_timeout_s`) | ADR-033 S2: 10 to 3600 seconds (default 600); a clone that passes it is stopped and is `UNKNOWN_OUTCOME`, never retried. |
| `CIRAK_PROJECTS_TRUST_PROJECT_CONFIG` (`projects.trust_project_config`) | ADR-033 S3: comma-separated project **names** (the name shape, no duplicate, no empty element) whose OpenCode project configuration (`.opencode`, `opencode.json(c)`) the operator trusts, so the session after the clone is created in spite of it (default: none). File-only; no tool or console field can change it. |
| `CIRAK_PUBLISH_ENABLED` (`publish.enabled`) | ADR-022 A3 PUB-1: `1` or `0` (default `0`). Turns on `publish_branch`; it also needs the lifecycle mode `publish` on `projects.clone_root`, `publish.credential_file` and `publish.credential_helper`, and a workspace runtime; a configuration that sets the key without the rest does not start. |
| `CIRAK_PUBLISH_CREDENTIAL_FILE` (`publish.credential_file`) | ADR-022 A3 PUB-1: the Bridge's own write token for the branches it publishes, a regular `0600` file of the service user. It is **not** `projects.credential_file` (refused if equal) and not the console's GitHub connection. Named in the Claude deny list. Read only by the helper git runs. **The file need not exist when the Bridge starts** (FIX-W25, D158): none, an empty one or one just removed leaves publishing "not set up yet" (`publish_no_credential`) until the console's token form writes it; a file that is there but unsafe (a mode others can read, not the service user's, a link, a directory, a FIFO, two links) does not stop the start either (FIX-2203): publishing is then not usable (`publish_no_credential`), and the card and `cirak doctor` say why. Only `publish.credential_helper`, the operator's executable, still refuses the start. |
| `CIRAK_PUBLISH_CREDENTIAL_HELPER` (`publish.credential_helper`) | ADR-022 A3 PUB-1: the absolute path of the credential helper git runs for the one repository it pushes to (checked as `projects.credential_helper`). |
| `CIRAK_PUBLISH_MAX_BUNDLE_BYTES` (`publish.max_bundle_bytes`) | ADR-022 A3 PUB-1: the largest bundle the Bridge accepts from a helper container (default 64 MiB). |
| `CIRAK_PUBLISH_MAX_COMMITS` (`publish.max_commits`) | ADR-022 A3 PUB-1: the most commits one publication may hold (default 200). |
| `CIRAK_PUBLISH_MAX_PER_HOUR` (`publish.max_per_hour`) | ADR-022 A3 PUB-1: publications an hour in all (default 10). |
| `CIRAK_PUBLISH_MAX_OBJECT_BYTES` (`publish.max_object_bytes`) | ADR-022 A3 (FIX-2143, review #2138 P1-2): the largest blob a bundle may carry, listed by git in the throwaway repository before anything is pushed (default 16 MiB, `publish_too_big`). |
| `CIRAK_PUBLISH_ACCEPT_SAME_USER` (`publish.accept_same_user`) | ADR-022 A3, D155: where a Claude harness runs with a shell as the Bridge's own user the publishing token file is in the agent's reach, and publishing refuses to start (`publish_credential_exposed`) unless this is `1`: the operator states he knows it AND states both conditions of D156: the token is a fine-grained token scoped to **one repository**, and `main` of that repository is protected by a **ruleset** (the Bridge cannot verify either). `cirak doctor` and the console say both in a sentence. Default 0. |
| `CIRAK_PUBLISH_MAX_OPEN_PULL_REQUESTS` (`publish.max_open_pull_requests`) | ADR-022 A3 PUB-2: the most open pull requests from Cirak a project may have (default 10, 1 to 100: one page of GitHub's list; another value does not start). Counted from GitHub's open list and `published.json` before each pull request; more open pull requests than one page fail closed (`publish_pr_limit`). |

- **Routes:** `/` (Overview, ADR-023 A2 S4) and `/sessions` (the session list, grouped), `/session/<harness>/<id>` (detail, executions, diffs),
  `/session/<harness>/<id>/turn/<message>` (one turn's diff), `/session/<harness>/<id>/timeline` with its JSON twin
  `/api/session/<harness>/<id>/timeline` (`?before=<cursor>&limit=<n>`) and the per-item expand page
  `/session/<harness>/<id>/timeline/item/<message>[:<part>]` (ADR-031 S4: redact-then-truncate, 8 KiB per text), `/api/state` and
  `/api/state/session/<harness>/<id>` (the JSON view models the page polls while it is visible: 5 s list, 2 s detail),
  `/executions`, `/catalog` and `/health` with their JSON twins `/api/state/executions`, `/api/state/catalog` and
  `/api/state/health` (ADR-023 A1, slice S3a), `/audit` (`?page=N`) and `/api/audit` (the 1000-entry audit ring),
  `/dashboard.css`, `/dashboard.js` (the core), the page scripts `/dashboard-list.js`, `/dashboard-detail.js` and
  `/dashboard-audit.js` (ADR-023 A1.17, D34) and the theme script `/theme.js` (A1.6 JS-2, slice S3b).
- **Per-page scripts (ADR-023 A1.17, D34).** The dashboard script is a core, `dashboard.js`, that every page loads, and
  one script per page kind loaded after it: `dashboard-list.js` (sessions), `dashboard-detail.js` (session) and
  `dashboard-audit.js` (audit, only when the page has a filter and rows). Each file is at most 16 KiB and all of them at
  most 40 KiB (D94, 2026-12-22, raised the sum from 32 KiB; still pinned at 40 960 bytes). The harness profile pages
  `/profiles` and `/profiles/{name}` load `dashboard-profiles.js` (task #1529), the forms that POST to the console gate's two
  profile templates; the page of one profile also loads `dashboard-connections.js` (ADR-038 A4 CN6, D107: the OpenCode provider keys, at most 4 KiB, outside the D94 sum); a deployment the Bridge refuses shows those forms disabled and loads no script; the pages that need nothing more (executions, catalog, health, the turn page) load the core alone. The
  page scripts use only `window.cirakDash`, which the core exports. CSP, the no-inline-script rule, GET only and the
  forbidden-API scan are unchanged and apply to every script.
- **Light theme and the toggle (ADR-023 A1.6 JS-2, A1.9 S3b).** The stylesheet carries the dark tokens (the default) and
  the light tokens twice, identical: in a `prefers-color-scheme: light` block (unless the dark choice is made) and in the
  `:root[data-theme="light"]` block of the toggle's explicit choice; `:root[data-theme="dark"]` sets `color-scheme: dark`.
  `theme.js` (at most 1 KiB, its own file, outside the 40 KiB of the dashboard scripts) is a blocking
  `<script src="/theme.js">` in the head of every page. It sets `data-theme` from `localStorage` key `cirak-theme`
  before first paint **only when the stored value is `dark` or `light`** (anything else is ignored and removed), and shows
  the toggle, a button in the top bar that is `hidden` in the markup and so absent without script; a click switches the
  theme and stores the choice. A blocked or full `localStorage` is caught and ignored: the theme still switches for the
  page. `localStorage` is used by no other script and for no other key (a test refuses it). `window.cirakDash` is frozen.
  The instance label and the token badge stay on the 503 pages, the build row of `/health` shows the whole revision and the
  `/executions` footnote says the list is capped at the newest 200.
- **Security checks on every route:** a `Host` not on the allowlist (TCP) is 400; an `Origin` header
  whose host is not on the allowlist is 403, and on the unix socket any `Origin` is 403; a method
  other than `GET`/`HEAD` is 405; four data requests and eight requests in flight at once, the rest
  refused at once (503, never queued); a 5 s bound per request; responses carry a CSP and
  `Cache-Control: no-store`.
- **Rows (D17 Q6):** exactly the sessions the existing authorization lists (the ACL, the same set as
  `list_sessions`, sorted by native ID), then one pending row per `claudecode:` ACL entry (no native
  call, "ADR-021 pending") and, in the single-user mode, the Claude sessions admitted by root exactly as `list_sessions` admits them
  (re-listed on each refresh, one discovery reused for at most 2 s; the discovery is single-flight and bounded to 10 s, and a request whose own deadline ends first sees the Claude part as unavailable). A session whose admission is revoked (its directory moved) stays listed and served by detail and timeline for **at most 2 s, never beyond**; the MCP tools re-check on every call. When the lifecycle catalog is configured (ADR-022), each row carries
  `lifecycle_root`, the lifecycle root that contains the session directory, **as a label only**: the
  rule is that of `list_catalog` (ADR-022 6.1), so a session under a lifecycle root that the ACL does
  not list is **not** shown (reading it would need the O2 flag, D16 Q7). The production Bridge wires the
  lifecycle configuration from `CIRAK_LIFECYCLE_CONFIG` (D22), so the label appears when it is set.
- **Claude history cache (DASH-CLAUDE-DETAIL):** a Claude row's title, last activity and execution list are derived from
  the ADR-021 history store through a per-session cache bounded to 256 entries with a 2 s TTL (the oldest dropped when
  full), and each entry holds **only the small derived values** (the title, the last activity time, the reduced execution
  list) — never the full `ReadResult` records, which can be up to 16 MiB of prompts, assistant text and tool inputs. The
  detail page's compact transcript reads the store once per page and is not cached; an expired or evicted cache entry
  retains no record payload.
- **Archived (D17 Q7):** sessions the archive overlay reports archived are hidden by default; the query
  `archived=1` (exactly that value, on any data route) shows them with an `archived` marker. The
  overlay is the persisted overlay of ADR-025 when `CIRAK_OVERLAY_DIR` is set (D22), otherwise empty. An
  overlay that cannot answer fails the call (503), as `list_catalog` does: a session is never listed or
  hidden by a guess.
- **Redaction:** diff paths and patches and the audit ring values are redacted with the shipped list
  (`sk-ant-`, `ghp_`, `github_pat_`, `AKIA...`, private-key blocks, bearer tokens) plus the operator
  patterns. A convenience, not a guarantee.
- **JSON model fields** (`/api/state*`): `harness`, `id`, `title`, `root` (the session directory),
  `lifecycle_root` (omitted when none), `archived` (omitted unless true), `state`, `guard`,
  `current_execution`, `last_activity`, `href`. Additive display fields (ADR-023 A1, slice S1; every one is
  text the page shows, computed by the server so the script decides no label, and none depends on the
  clock, so the ETag stays stable): `harness_name`, `state_label`, `state_tone`, `guard_text`, `path_short`,
  `last_activity_iso` (omitted when unknown); the list model also carries `count` and `count_text`.
  The page polls only while the tab is visible and sends one request when it becomes visible again (A1.7).
- **Executions, catalog, health, audit and the top bar (ADR-023 A1, slice S3a).** Every page is server-rendered and
  needs no page script: they load the core `dashboard.js` alone (D34, above), and the Refresh link is the no-JS
  refresh of A1.7. **The poll intervals A1.7 names for these pages (executions and catalog 5 s, health 30 s, the first
  audit page 10 s) are not implemented**: that needs script bytes the cap does not leave; the JSON twins exist and obey
  the limiter, the ETag and the cache, ready for a later slice.
  - **`/executions`** lists the executions of **exactly the sessions the Sessions list lists for the request**: the
    Source's `Executions` filters the Manager's snapshot by the scope set the same call chain produces (the ACL, the
    archived flag, the `claudecode:` rows), **before** the Sessions page's 200-row display cap (so an execution of the
    201st session is listed), newest first, capped at 200 **after** the filter. An execution whose session is not in
    the scope set is never shown, with or without `?archived=1`; an archived session's executions appear only with it.
    The Session column is built from the harness-qualified session ID split at its first colon and links to
    `/session/<harness>/<id>`; an ID the routes would refuse is shown without a link. The page says that it includes
    sessions beyond the first 200 shown on the Sessions page, that a restart empties the list (ADR-010) and that archived
    sessions' executions are behind the archived filter. No new native read.
  - **`/catalog`** groups the Sessions list by the lifecycle root that contains each session (a label only: it widens
    nothing, ADR-022 6.1), roots in alphabetical order and the sessions under none last, with the archived filter and
    the Sessions page's 200-row cap. It uses `Source.Sessions`: there is no catalog-specific reader.
  - **`/health`** is a key/value list: the version, the build (the VCS revision, or "unknown"), the connector token
    expiry (remote mode only, as an absolute time), the lifecycle, the permission relay and Claude Code as On/Off chips
    (one row each), the reachability of each harness **taken from the outcome of the last session-list read** (no native
    probe of its own; a harness not yet read is "Not read"), and the audit feed (on/off and fill). A field the Source does
    not report is left out, not defaulted. `Source.Health` carries no secret: the token's expiry is a timestamp from the
    read-only getter `security.Remote.Expires()`, never the token, the Host or the origin.
  - **`/audit`** shows the ring in pages of 100 (`?page=N`: digits only, 1 to the last page; anything else is page 1 and
    is never reflected), newest first. The event is a neutral chip and the outcome a chip from a fixed label map (a test
    scans the AUDIT-01 writers, so a new outcome without a label fails); an unknown word is shown escaped in a neutral
    chip. The ring is the process audit and is **not** ACL-filtered (A1.0). `/api/audit` is unchanged (the whole ring).
  - **The top bar** carries, after the five destinations, the optional instance label (`CIRAK_DASHBOARD_LABEL`, at most
    40 bytes of letters, digits, space, dot, underscore and hyphen, default none; an invalid value is a startup error
    and a `config check` refusal that names the variable, never the value; it is not an ADR-027 schema key, only a name
    `config check` knows) and, in remote mode only, the connector-token expiry badge: neutral, warn under 60 minutes,
    error once expired, the absolute time in its title. The badge is computed from `Source.Health`; a Source that cannot
    answer leaves it out and the page still renders.
- **Liveness badges and poll fields (ADR-017 A2 S5).** The sessions list's current-execution cell, the `/executions`
  rows and the detail timeline show the independent A2 badges: **Stalled** (`NO_PROGRESS`), **Retrying** /
  **Retry overdue** (with attempt/max and the next attempt), **Provider error**, **Tool running** (the
  `TOOL_RUNNING_LONG` explanation, the bounded tool name and elapsed), **Unreachable** (`HARNESS_UNREACHABLE`, with
  `unavailable_since`), and one **Unknown** for any word outside the closed maps. A wedged retry keeps both its
  degradation badge and **Stalled**; a `busy` running tool keeps **Stalled** and **Tool running**; an absent status
  never shows a stale tool as running. The detail report adds the reason fields, `cause_hint`/`cause_source`, the
  retry/tool fields, `progress_source`, `unavailable_since` and `observed_at`. The `/api/state` and
  `/api/state/session/*` models gain the same optional `liveness` object (closed words, bounded values, absolute
  timestamps only; `badges` carries the HTML labels); the `/api/state/executions` rows carry the same optional `liveness` object (in S3a it was a string); the live polls update the list rows and the detail cell in
  place where the page already polls. No new route, token, write or free text.
- **Sessions grouped and the four-destination nav (ADR-023 A2, slice S3, D50).** A new GET route `/sessions` serves the session list grouped by repository
  (the session's root; the ADR-033 project name will replace it when a source holds one): one section per group with a heading (the shortened root, its
  full root as the tooltip, "No repository path" for sessions without one), a count line, and a table of status-first rows (state chip, then the session
  cell with the harness badge, the title or ID, an Archived chip, and the non-empty lifecycle root, guard and current execution as text of that cell, then
  the last activity; a column that no row uses is not drawn). Every session is in exactly one group; the groups are ordered by the newest activity of their
  rows (newest first, a row without a time is oldest, ties by root) and the rows keep the list's own order; the 200-row cap and its note are unchanged. The
  filters of A1 (search, state, harness) keep working and hide a group none of whose rows is shown. `/` serves the Overview of S4 (its JSON twin is
  `/api/state/overview`); `/api/state` is **unchanged** (the flat model; the page script groups it the same way, and the two renderings are compared by a test); the
  "Show archived" toggle (`?archived=1`) replaces the Catalog destination and keeps its own base (`/sessions`). The top bar now has **four**
  destinations, Overview (`/`), Sessions (`/sessions`), Audit and Health; `/executions`, `/catalog` and their JSON twins keep working (bookmarks, the gate
  allowlist) and mark no destination. The console gate's exact-route allowlist gains `/sessions` (GET and HEAD only; the pin test lists it). No new script,
  token, write or free text. **Redaction (DQ6):** every list row (the `/` and `/sessions` pages, the `/api/state` JSON twin and the catalog) goes through the page's
  redactor and the display caps for its title, root and lifecycle root, before the paths are disambiguated and before the rows are grouped, so the group
  heading and its tooltip are built from the redacted root (two sessions whose roots differ only in a secret share one group).
- **Session page v3 (ADR-023 A2, slice S2).** The session page gains a header chip row (harness, state, model, agent, repository, last
  activity; the identity block is a closed `<details>`), the **visual execution timeline** (one bar per execution on a zero-based time axis,
  drawn by the template as inline SVG from typed numbers, labels and the executions table in HTML as the linked text alternative), Timeline
  and Changes side by side from 72 rem, and diff stat bars in the file lists of the session and turn pages. The `/api/state/session/*`
  executions gain optional `model` and `agent` strings (the execution record's own per-prompt selection, passed through the page's
  redactor and capped at 128 and 64 characters); the session `title`, `root` and `lifecycle_root` of that model pass the same redactor.
  No new route, token, write or script; the chart is rendered with the page and refreshes when the page reloads on a changed execution set.
- **Session detail (ADR-023 A1, slice S2).** The header card (copyable ID: the button is hidden until the script runs
  and the clipboard can be written, the ID is selectable text), the **execution timeline** (state chip, execution,
  start with its absolute time, duration, a liveness cell), and the changes of the working tree (totals, the redaction
  count, a file list with the status word and `+N -M` counts, one `<details>` per file with the first open, the
  unified diff as text with the `+`/`-` character kept on every tinted line; Claude Code diffs stay unavailable). Under
  the **current** execution a detail row carries the **liveness report** (ADR-017): native status, retry attempt and
  next attempt, last native progress, the stall reason as a chip with its plain-language sentence, the A2 degradation
  reason, cause hint, running tool and explanation, the thresholds, the observation time, and the fixed note "This is a
  report, not a verdict; the Bridge takes no action." The page **keys on `stall_reason`, never on `stall_suspected`
  alone**, and a word it does not know is shown as "Unknown" with a fixed sentence, never as received. A pending native
  permission is a secondary-tinted row, "Awaiting a human": the count and, only when the Bridge attributes a request to
  the execution (ADR-024), its tool, kind, pattern count and scope digest; never a pattern, an ID or native text, and
  with the default incarnation mode off it says it is not attributed and to answer it in OpenCode. The detail JSON model
  carries, for the current execution only, `report` and `permission` as the same parts the page renders, and a `sig`
  (the shape of the timeline): the script updates the report and the permission row in place and reloads the page when
  `sig` changes. The model contains no relative time, so its ETag stays stable.
- **Status:** the native response shapes behind the diffs are read from upstream source and are
  **UNVERIFIED against a live server**; the live acceptance (R-DASH) is **NOT_EXERCISED**.

- **The Overview links and the Sessions filter (rc.6 hotfix, D68).** On `/`, the repository name, each state chip, the running figure and the state-bar legend are GET links:
  `/sessions?repo=<key>[&state=<word>]` (key: the first 12 hex characters of the SHA-256 of the session root; words: `idle`, `running`, `waiting` or `waiting_for_permission`, `unknown`,
  `stalled`, the last meaning a running session whose current execution has a liveness stall reason) and, for completed and failed executions, `/executions`; `archived=1`
  is carried along. `/sessions` filters its rows by those two values, says so with a "Clear filter" link and **does not poll** while filtered (the list script rebuilds the
  unfiltered model). A value outside its closed shape is ignored, never an error. The console gate forwards `repo`, `state` and `harness` (`opencode`, `claudecode`)
  on `/sessions` only. The overview JSON twin carries none of the links. An upstream 404 on an allowlisted exact page route is journalled by the gate as
  `console_access` `outcome=upstream_not_found`, `reason=route_not_served` and passed through unchanged.

### Discovery bootstraps native instances (H4A-F2, 2026-11-05)

Read-only discovery and inspection tools (`list_sessions`, `find_sessions`,
`list_repositories`, `get_repository`, `get_session`, `get_harness_capabilities`)
can make OpenCode load (bootstrap) the instance of any ACL'd session directory,
also on a `CIRAK_READ_ONLY=1` Bridge. Every ACL lookup (`GET /session/:id`) is
routed to the session's own directory, also for a workspace-bound session: OpenCode
keeps every `GET /session…` request on the local control plane and forwards only
other session calls (prompt, abort) and `/session/status`/`/permission` with
`?workspace=` to a workspace target (corrected 2026-11-05, see
docs/design/F2_WORKSPACE_ROUTING.md). The directory-scoped status, permission,
`/agent` and `/doc` reads target that directory too. OpenCode v1.19.4
(`anomalyco/opencode` `148842ef`) boots each directory once and caches it
(`project/instance-store.ts:108-124`). Bootstrap merges every `opencode.json(c)`
and `.opencode` directory from that directory up to the worktree root (`/` for a
non-git directory), writes `.gitignore`, starts a background npm install with
scripts disabled, and **imports and executes the plugins** found there
(`project/bootstrap.ts:30-43`, `config/config.ts:420-478`,
`config/plugin.ts:18-29`, `plugin/loader.ts:135-140`, `plugin/index.ts:114-124`,
`:181-253`). Details are in docs/ROADMAP.md, "F-2 verification note".

Therefore `CIRAK_ALLOWED_SESSIONS` and `CIRAK_ALLOWED_ROOTS` must contain only
sessions in workspaces whose `.opencode` content, along the whole path up to the
worktree root, the operator trusts. Listing sessions is not side-effect free in
OpenCode even though the Bridge itself executes nothing. A workspace-bound session
(non-empty `native_workspace_id`) is served by its workspace's instance, so the
Bridge makes no directory-scoped discovery request for it. `send_prompt` preflight
is unchanged and still reads directory-scoped status and permission for the
prompted session.

Session fields gain optional repository/workspace objects, parent_session_id,
harness_instance_id, native_project_id, native_workspace_id, native_state and
native_state_inferred_from_absence, and (F-5, 2026-11-06) native_unfinished_message.
Existing required fields remain. Omitted
native_state means native status was unavailable (failed read); see "Session state
and the Bridge guard" for when absence from a successful read is reported as idle.

### Session state and the Bridge guard

Accepted by the maintainer 2026-11-04 (ADR-012 state semantics, option b). Applies to
`get_session`, `list_sessions` and `find_sessions`. Precedence: a failed permission
read gives `unknown`; otherwise a pending native permission for the session gives
`waiting_for_permission`; otherwise:

- **This Bridge holds the session's busy guard:** state follows the held execution and
  is never `idle`. `submitting` (including a reservation not yet submitted) and
  `running` give `running`; `waiting_for_permission` stays `waiting_for_permission`
  (a pending permission cannot release the guard); `unknown` gives `unknown`. Native
  status is ignored for `state` and is reported only in `native_state`.
- **No guard:** native status maps explicit `idle` to `idle`, `busy`/`retry` to
  `running`, and unrecognized (for example a future native type) or unavailable
  (failed status read) status to `unknown`.
- **Absent from native status (F-4, 2026-11-04):** OpenCode 1.19.4 deletes a session
  from its per-directory status map when it becomes idle and reports `idle` for any
  absent session, so `GET /session/status` lists only non-idle sessions. A session
  absent from a *successful* status read of its own directory-scoped client is
  reported with `native_state: "idle"` and `native_state_inferred_from_absence: true`.
  `state` is `idle` only if, in addition, the permission read succeeded, no native
  permission is pending for the session and this Bridge holds no guard for it; the
  precedence above still applies (failed permission read -> `unknown`, pending ->
  `waiting_for_permission`, held guard -> never `idle`). An explicit native `idle`
  entry omits `native_state_inferred_from_absence`. A failed status read omits both
  fields and never yields `idle`; a 2xx `null` status body counts as a failed read.
- **Workspace-bound sessions are excluded from absence inference (R2-PR16-REVIEW,
  2026-11-04):** OpenCode 1.19.4 routes session-bound requests by the session's
  `workspaceID`, but `GET /session/status` carries no session ID and is served by the
  `?directory=` instance, so a session with a non-empty `workspaceID` can be busy in
  its workspace instance and still be absent from the map the Bridge reads. For such a
  session absence gives `state: "unknown"` with `native_state` and
  `native_state_inferred_from_absence` omitted. Since H4A-F2-FOLLOWUP (2026-11-05)
  discovery makes no directory-scoped status or permission request for such a
  session at all, so it is always reported `unknown` without `native_state`
  (a held Bridge guard maps as for a failed permission read: `unknown`). Its
  repository/workspace objects still come from local filesystem inspection.
- **Unfinished native assistant message (F-5, 2026-11-06):** an OpenCode restart
  during a tool call can leave an assistant message without `time.completed` while
  the session is absent from native status. `send_prompt` admission refuses such a
  session (`SESSION_BUSY`, "unfinished native assistant message"), so discovery must
  not call it idle. When the rules above would give `state: "idle"` (observed or
  inferred native idle, permission read succeeded, none pending), the Bridge reads the
  session's native history and applies the same predicate admission uses
  (`opencode.UnfinishedAssistant`: any assistant message with
  `time.completed <= 0`):
  - an unfinished assistant message gives `state: "unknown"` and
    `native_unfinished_message: true` (field omitted otherwise);
  - a history read that fails, times out, is refused by the bounded-call limit or
    returns a 2xx `null` body gives `state: "unknown"`, never `idle`;
  - all assistant messages completed (or none) leaves `idle` unchanged.
  `native_state` and `native_state_inferred_from_absence` are reported as before. A
  held Bridge guard still wins (state follows the guard). Pending-permission,
  busy/retry and workspace-bound sessions are not idle, so their history is not read
  for state and their state is unchanged. A session for which this Bridge holds the
  guard is not read either (the guard decides its state), so it never carries
  `native_unfinished_message`. History reads go through the F-3
  `internal/bounded` policy: one in-flight read per (endpoint, directory, session,
  page size), at most 8 running, each bounded to 3 s.
  - **`get_session` is authoritative:** it reads the full history, exactly as
    admission does.
  - **`list_sessions` / `find_sessions` read only the latest page:** they use
    OpenCode's bounded latest-page route (`GET /session/{id}/message?limit=10`; OpenCode
    1.19.4 `148842ef`, `packages/opencode/src/server/routes/instance/httpapi/handlers/session.ts:106-128`
    and `packages/opencode/src/session/message-v2.ts:438-479`, newest rows by
    `time_created DESC` with `LIMIT n+1`). At most four reads run at once, and the
    whole phase is bounded to 3 s. Sessions not checked within it are `unknown`;
    the listing itself does not fail. An unfinished assistant message older than
    the latest 10 messages is not seen there, so list/find may show `idle` where
    admission refuses. Call `get_session` before a mutation.

The guard is per Bridge process: another Bridge or native client is not visible
(ADR-010). The guard is read without native I/O. Session state is a non-atomic
observation and never completion proof; use execution status/result. In particular,
`idle` (explicit or inferred from absence) only means no native work was observed for
the session at read time: it does not prove that a submitted prompt ran, finished or
succeeded, and absence cannot distinguish "finished" from "never started", "aborted"
or a native instance that lost in-memory status (for example after restart).
Parent links require separate authorization; unapproved children stay invisible.
Repository/workspace hashes and endpoint IDs are metadata locators, not grants.
Canonical path authorization now also rejects symlink aliases and unclean paths.
See ADR-012/013 and H4_A_EVIDENCE for exact support and limitations.


H4-A review correction: list_sessions now shares the <=1000-ACL/10s registry
pipeline and explicit oversize/deadline errors, preserving its input and success
shape. Directory evidence is shared per request only (four workers/request, two
admitted discoveries/Server), never presented as atomic state. Optional display_name
is printable and bounded to 128 characters; workspace linked_worktree is optional.
No remote URL is exposed. Confined metadata reads replace Git subprocesses; unsafe
storage leaves repository/workspace absent. See H4_A_REVIEW_FIXES for exact Git
layout limits, installed history ordering, authorization separation and rollback.

H4-A F-3 (blocking storage): repository/workspace inspection runs off the request
path. If a storage call blocks (for example a hung NFS or FUSE mount), the caller
stops waiting at the request deadline or after 2 s, whichever is first, and the
session is returned with repository/workspace absent, exactly as for unavailable
storage; no partial or fabricated identity is reported. Concurrent requests for
the same session policy and directory share one in-flight inspection; at most 16
inspections run at once per Bridge process, and further ones are treated as
unavailable without touching storage. A result that completes after every waiting
request has returned is discarded, not cached; the next request inspects again.
A storage call that never returns cannot be cancelled from Go: its inspection keeps
its slot until the call returns, which may only happen when the Bridge restarts.
Until then every request for that policy, session and directory waits the request
deadline or 2 s (whichever is first) and gets repository/workspace absent, and
once 16 such inspections are stuck every repository/workspace lookup in that
Bridge process is unavailable (fail closed). Recovery from a permanently hung
mount may therefore require a Bridge restart.

H4-A F-3 (workspace authorization check): every session-scoped tool and discovery
check that the session's directory is canonical and under an approved root
(`EvalSymlinks`, root `Stat`). That check now runs through the same bounded
mechanism as repository inspection (`internal/bounded`): it stops waiting at the
request deadline or after 2 s, concurrent checks of one policy and directory
share one in-flight check, at most 16 checks run per Bridge process, and no
result is cached. A check that does not complete is never treated as allowed.
The tool returns `{code: "UPSTREAM_TIMEOUT", retryable: true}` ("workspace
authorization check did not complete; storage unavailable") instead of
`FORBIDDEN`, because the outcome is unknown rather than a denial; discovery
tools (`list_sessions`, `find_sessions`, repository tools) return the same error,
and a parent link whose check does not complete is not shown. For
`send_prompt` and `interrupt_execution` this happens before admission, so nothing
is submitted to the native harness and the call may be retried. A check stuck in
a call that never returns keeps its slot as described above.

**`interrupt_execution` result and aborted tool parts (H4-F1, H4-F2).**

- `interrupt_execution` returns the execution state **at request time**. It can
  still be `running`: the native abort is asynchronous and the Bridge does not
  wait for the turn to end. The client must poll `get_execution_status` for the
  terminal state (`interrupted`, or whatever the native evidence proves).
- Native part status is not outcome evidence. After an abort, an OpenCode `bash`
  tool part can read `status: completed` with no exit code. The Bridge's
  `interrupted` comes from the assistant message's `MessageAbortedError`
  (`info.error`), never from a part. Never read a part alone as success, and do
  not treat `completed` on a tool part of an aborted turn as the command having
  finished.

Execution manager workspace checks (EXEC-FS-BOUND-IMPL, 2026-11-05;
docs/design/EXEC_FS_BOUNDING.md). The `EvalSymlinks`/`Stat` identity checks inside
the execution manager run through their own bounded group: 2 s per call or the
caller's deadline, at most 8 running, one in-flight call per operation and path,
no caching. A check that does not complete is never a pass and never an identity
mismatch:

- **`send_prompt` admission:** the session reservation is released, nothing is
  submitted, the key is not accepted. `UPSTREAM_TIMEOUT`, `retryable:true`. A retry
  with the same key is a new admission.
- **`send_prompt` replay (same key and payload):** `UPSTREAM_TIMEOUT`,
  `retryable:true`, and no execution snapshot. Retrying later replays the
  original execution.
- **Accepted, before the native prompt call:** the run ends `failed` with
  `local_failure.code = PRE_SUBMISSION_UNAVAILABLE` and the guard is released
  (the prompt was provably not invoked). The key stays bound to that failed run;
  a replay returns it and never resubmits.
- **`interrupt_execution`:** no native abort is sent. `UPSTREAM_TIMEOUT`,
  `retryable:true`. State and guard are unchanged.
- **Execution status and result** (and the MCP binding check before them):
  `UPSTREAM_TIMEOUT`, `retryable:true`, nothing exposed.
- **Observation after submission:** the execution stays or becomes `unknown`
  with `unresolved.reason = OBSERVATION_UNAVAILABLE`. It is never promoted and
  the guard is kept. The check of a correlated assistant message's working
  directory runs outside the execution's lock, so status reads, the session
  guard and discovery never wait on it.
  The re-validation after the native reads and that working-directory check
  never join a check that started earlier (R5-PR67-REVIEW P3-1): they always
  start their own call, so they observe the filesystem after the reads. Checks
  before the reads may share an in-flight call of the same operation and path.

`retryable:true` is set only where nothing was or will be submitted to the native
harness.


## ADR-014 execution identity and bounded admission (isolated review proposal)

Original seven and candidate eleven tool names, required inputs and output shapes
remain unchanged. There is no new adapter/runtime dependency or configuration.
Workspace validation additionally compares the accepted directory's os.FileInfo
identity using os.SameFile, including same-key and cached status/result reads.
Observed replacement returns FORBIDDEN without result content; internal Snapshot
remains authorization evidence and terminal records remain immutable.

### Accepted but never submitted (P2-REC-02B)

A failed fresh pre-Prompt metadata/identity check with no Runner.Prompt invocation
records an immutable local state=failed. Optional Execution.local_failure contains
{code: "PRE_SUBMISSION_UNAVAILABLE", recorded_at: <Bridge UTC timestamp>}.
Execution.error gives a sanitized local explanation. This is not a new MCP domain
error code. The status/result tool succeeds with a failed execution, as for other
retrievable execution outcomes. Local failure has no unresolved, ended_at or
reconciled_at; result messages is an empty array. The allocated message_id remains
correlation metadata and is not evidence of a native user message.

The internal submissionAttempted marker, not any error/reason string, determines
whether local finalization is allowed. It is set conservatively immediately before
native Prompt invocation and never cleared. Once invocation is attempted, timeout,
disconnect and missing history cannot prove non-submission: keep unknown and the
busy guard until native proof. Never automatically retry Prompt.

Local finalization retains execution/message IDs, key and fingerprint, releases
only that execution's session guard, and rejects interrupt_execution as
INVALID_INPUT without native Abort. Same-key/payload replay returns the same local
terminal outcome subject to existing authorization/workspace checks; changed
payload conflicts. A different key requires full fresh admission. Delayed reads,
probes and Close cannot change the local outcome or release a newer run's guard.
No guard-reset tool or native session mutation is introduced.

local_failure is additive and optional; existing seven and eleven tool names,
required inputs and required output keys remain unchanged. Native execution
failure has local_failure absent and native ended_at when terminal proof exists.
Clients that assumed every failed execution had native assistant output/ended_at
must handle local failure explicitly. Strict output-field allowlists need the new
optional field; no blanket strict-parser compatibility claim is made.

New reserved manager preflights share four admission slots and a five-second
budget including slot queueing; these are separate from reconciliation slots.
Current MCP authorization precedes this budget; same-key followers wait on the
original admission or caller cancellation. Admission deadline/cancellation before
acceptance releases its reservation without native Prompt. Close cancels and joins
managed admission cleanup without issuing native Abort. Caller cancellation after
acceptance does not cancel native work. The 300-second background monitor and
existing operator-controlled restart reconciliation boundary remain unchanged.

This detects observed replacement; it is not an atomic native-filesystem lease,
full isolation or protection from inode reuse, mount changes or swaps between
checks. Existing sessions whose workspace spelling is noncanonical are rejected.
- **Names after the task and by the craft (D166 and D169, tasks #2337 and #2338):** the workspace is the task's name, an agent a scientist's name by the kind of work from the list in `internal/crafts` (`nightingale`, `cezeri`, ...). `create_session{project}` with no `agent` picks one from the list by the plain words of `title`, else the next free one, never a taken name, `cezeri-2` when every craft is taken; the answer's `workspace.name_note` (one sentence, only then) says which. The shape of a name stays `^[a-z][a-z0-9-]{0,15}$` (ADR-022 A2).

### ADR-043 MSG-1: `send_message` and `resolve_message` (a message that waits until the agent finishes; registered only when the projects' registry directory is set)

| Tool | Required input | Success structuredContent |
|---|---|---|
| send_message | session_id, prompt (1 to 8192 bytes of printable text and line breaks), idempotency_key, optional when (`after`, the only way) | `{message_id, state, waiting_behind?, execution_id?, from?, since?, expires_at?, bytes?, replay?, note}`; state is `waiting`, `held` or `sent` |
| resolve_message | session_id, message_id, action (`send_now` for a held message, `take_back` for a waiting or held one) | the same shape; state `sent` or `taken_back` |

One message waits per session: a second from another principal is `message_waiting_exists` (the answer names who left the first), the same principal replaces its own; five wait per project, six per session and twenty per project in an hour (`message_limit`); a message lives 30 minutes (`message_expired` after). **The same `idempotency_key` is the same message** (`replay: true`); another text under it is `message_key_conflict`. **Only `completed` and `failed` send by themselves:** a message whose execution was interrupted, whose end is unknown or that the Bridge no longer knows (a restart) is `held` and goes out only by `send_now` (`message_not_held` for any other state). `get_session` carries `waiting_message` (`message_id`, `from`, `since`, `state`, `held_why?`, `waiting_behind?`, `bytes`, `expires_at`): **never the text**. Both tools are mutating (blocked when the Bridge is read-only) and write one `workspace_message` line per step (the ids, the sizes and a hash prefix, **never the text**). Closed words: `message_waiting_exists`, `message_key_conflict`, `message_too_long`, `message_text`, `message_limit`, `message_not_found`, `message_not_held`, `message_taken_back`, `message_expired`, `message_unavailable`.

### ADR-038 A17 DOCKER-1 DF-2: `workspace.docker.mode` (the filtered daemon; no new tool)

`workspace.docker.mode` (`CIRAK_WORKSPACE_DOCKER_MODE`, docker provider only) is `rootless` (the default: the socket is the rootless daemon's own, accepted as before by its owner and its access list) or `filtered`: the socket is a `cirak docker-filter`'s, and the Bridge accepts it by **who holds it** (every connection's peer is the socket's owner, never root or the Bridge) and by **what answers on it**: the filter's own `GET /_cirak/filter` (never forwarded, no version prefix, not on the provider's allowlist), which must say `filter: true`, that the daemon behind it is **rootless** (a rootful daemon is refused until volume mode exists) and **the daemon's uid**, which must be the same as the operator's `workspace.docker.daemon_uid` (`CIRAK_WORKSPACE_DOCKER_DAEMON_UID`; D189, DQ-R2482-1: required with this mode, a plain decimal uid above 0, refused with any other mode; **the Bridge never takes the uid from the filter's own word**, the answer is a cross-check) and is the user the state directory's access lists name (the filter's uid is the socket's owner and is not that; the configured uid is never root's, the Bridge's or the filter's). `cirak config check` says which row of ADR-038 A17 2.2 the person is in. A socket that does not answer as a filter is refused in this mode, and the filter's socket is refused in the plain mode (it has no access list). `cirak docker-filter --socket-gid GID` gives the filter's socket to a group the Bridge is in (mode 0660); without it the socket is the filter's own user's (0600).

`workspace.docker.uid_map` (`CIRAK_WORKSPACE_DOCKER_UID_MAP`, D256, TRIAL-FIX-8; `filtered` in the bind mode only) is the daemon's user map as the **operator states it**: the lines of the daemon's `/proc/<pid>/uid_map` joined by `;` (`0 1005 1;1 100000 65536`; every line three decimal numbers, at most 340 lines, one of them maps id 0 to `workspace.docker.daemon_uid`). It is for Cirak in a container, which cannot read that file (another PID namespace, a filter in between); on a host it is not set and the map is read from `/proc` as before. The Bridge judges the shape at its start and in `config check`, and **proves** it on the first workspace that starts: the container's user makes a file in `/work` and the host file's owner must be the uid the map says, or the start is refused with `workspace_uid_map` and the workspace is stopped. `cirak container-init --uid-map` writes it with the same rules before a byte is written.

### START-SPACE (task #2505): a Start needs less free space than a Create, and the console says why it was refused

- **Key:** `workspace.start_min_free_gib` (`CIRAK_WORKSPACE_START_MIN_FREE_GIB`, a whole number of GiB from 1 to 64, docker only; unset it is 2): the free space a **Start** of an existing workspace needs on the disk that holds `state_dir`. A **Create** keeps the larger of 10 GiB and twice the workspace's disk (ADR-038 7.6). Under an xfs project quota the quota is the bound, as before.
- **The refusal's numbers:** the workspaces socket answers a `workspace_quota` refusal with a closed `detail` beside `reason`: `{"quota":"free","free_gib":9,"need_gib":10,"for_start":true}`, `{"quota":"starts","max":10}` or `{"quota":"count","count":8,"max":8}`; the gate keeps only these kinds and whole numbers from 0 to a billion. The console writes them as text: "The server has 9 GB free; starting this needs 2 GB.", "10 starts in the last hour are used up.", "The server already has 8 workspaces, the most it may have (8)."; without a detail it keeps the one old sentence. Chat's answer already had the sentence with the numbers.
- **Before the press:** the Health page has a row `Disk for workspaces` (a host check: refuse below the start bound, warn below 10 GiB, none under a project quota or without the docker provider), the Settings row `Server health` says "the disk is too full for agents" or "nearly too full", and every page shows the chip "Disk too full for agents" or "Disk nearly full" in its top bar.

### ADR-038 A17 DOCKER-3: `cirak container-init` and `cirak container-health` (no new tool; experimental)

`cirak container-init --config F --token-file F --tls-cert F --tls-key F --lock-dir D --listen IP:PORT --public-origin https://H --principal N [--valid-for 168h] [--with-workspaces --templates F --state-dir D --artifact-dir D --docker-host unix:///S --daemon-uid UID]` writes, once, a configuration the program's own **loader** accepts (`cirak config check` is run on it in CI, plain and with the compose file's environment; mode **0600**, `acl.roots` one empty directory beside the lock directory, `/var/lib/cirak/roots`, and with the workspace flags `workspace.docker.daemon_uid` from `--daemon-uid`: D189; `server.listen`, `server.public_origin`, `server.principal`, `server.tls.*`, `token.file`, `token.expires`, `writer.lock_dir`, `limits.token_max_lifetime`, and with `--with-workspaces` the `workspace.*` keys with `workspace.docker.mode` `filtered`), a connector token (32 random bytes, a 0600 file, **never printed**) and a self-signed ECDSA certificate for the listen IP (a year; 0640, its key 0600). The token ends at `token.expires`; the log prints the day and the command that renews it (`token rotate` run in the init service, then a restart of `cirak`). Everything the daemon would refuse (a wildcard or public address, a plain or path-bearing origin, no principal, a life past 168h, a relative path) is refused before a byte is written; it **never overwrites** a file (one in the way leaves nothing written), and when the configuration is already there it changes nothing and exits 0. `token.expires` is the start plus `--valid-for`. `cirak container-health --addr IP:PORT --cert F` is healthy (exit 0) when the listener answers a TLS handshake with exactly that certificate; it sends no request.

### ADR-038 A17 DOCKER-1b: volume mode (`workspace.docker.state_volume`, `workspace.docker.apps_volume`; no new tool; experimental)

- **Keys:** `workspace.docker.state_volume` (`CIRAK_WORKSPACE_DOCKER_STATE_VOLUME`) and `workspace.docker.apps_volume` (`CIRAK_WORKSPACE_DOCKER_APPS_VOLUME`): a Docker volume name (letters, digits, underscore, dot, dash, at most 64), docker provider and `workspace.docker.mode` `filtered` only. The state volume is the volume the Bridge's container mounts at `workspace.state_dir`; the parts volume the one it mounts at `workspace.apps_dir` (each needs the other: a parts directory with no parts volume is refused, and a parts volume with no directory, and the same volume twice).
- **What changes:** the Engine speaks API v1.45; every bind of the provider's body is sent as a volume mount (`Source` the volume, `VolumeOptions.Subpath` the path inside it); a daemon that is not rootless is taken, **only** through a filter in volume mode (`cirak docker-filter --state-volume NAME [--apps-volume NAME]`, which admits no bind and answers `volume_mode` true in `GET /_cirak/filter`; the Bridge refuses a filter whose `volume_mode` is not its own). `cirak config check` says what the mode is and what it leaves reachable.

**PUBLISH-WHY-EARLY (task #2775, D224 (3)).** `create_session` (and `get_session`'s workspace) carry `workspace.publish_why`: every word that stops `publish_branch` now, in the order a person can settle them (`publish_no_credential`, `publish_off`, `publish_project_off`, `publish_public_repository`, `publish_credential_exposed`), each `{word, sentence, page}` with the publisher's own fixed sentence and the console page where it is settled (`/settings/publishing` for the token and Cirak's switch, `/projects/<name>` for the project's switch and its yes to a public repository, none for the operator's own risk). The words come from the gate that refuses (`publish.Publisher.Whys` runs `gate` to its end), so they cannot differ from a publication's refusal or from `can_publish`; a refusal still names the FIRST word in the order the publisher checks (unchanged). The repository's visibility (GitHub) is asked only when no other word holds, as before. `list_projects` says `can_publish` and `publish_why` per project **from what the Bridge knows without contacting GitHub**: with no word and the visibility not known (no yes for a public repository and nothing learned in the last minute) `can_publish` is absent, not guessed. `workspace.reason: no_github_login` is gone.

### ROOM (D222, task #2759): the room for a workspace, said before a session is opened

- **Two limits, said apart everywhere:** this server has room for `max_workspaces` workspaces, running and stopped (the lifecycle file, the operator's; default **24**, was 8: a
  sleeping workspace costs only disk, which has its own bounds), and a project may have its own number of workspaces (the console, on the project's page; default 1).
- **`list_projects`** gains `workspaces: {used, limit, room}` (the server's) and per project `room: {project?: {used, limit, room}, next, reason?, sentence?}`: `next` is `room` or
  `no_room`; `reason` the bound that refuses: `server_full`, `disk_free`, `disk_sum`, `memory`, `starts` (or `unknown`); `sentence` the refusal's own plain words. A project with a
  running workspace has room; a sleeping one is asked with the provider's start bounds (free disk of a start, the memory sum) and the start cap; a project without a workspace with
  the create bounds (count, free disk, disk sum) and those of its first start. The same functions refuse in `create_session`.
- **`onboard_repository`** is never refused for want of room; its answer carries the same `room` and `workspaces`.
- **`list_catalog`** gains `room: {workspaces: {used, limit, room}, list: [{id, name?, project?, agents, state, last_used?, disk_gib}]}` (read only, the ones asleep longest first,
  at most 64, only workspaces of projects the caller may see; a workspace of no project is the fixed owner's) and each project's `room`. No tool removes a workspace.
- **`create_session`**: a `workspace_quota` (count or free disk) or `workspace_disk_full` refusal appends up to eight sleeping workspaces, longest first (`<project>/<name>` or the
  id with "no project", since when, disk) and the console's Workspaces page. The count sentence says it is the server's limit, not the project's.
- **The console's Workspaces page** says "N of M" at the top: the server's workspaces against `max_workspaces`. A card of a workspace that can go (no project, recorded stopped
  and not running by the daemon's word, no session running, last used 5 days ago or more; never used is not marked) says "Can go: ..." and that removing it exports its work first.
  Nothing is removed by itself.

- **OC-UNKNOWN (task #3214):** a run whose native status is busy or retry and whose monitor is still on is not called `unknown` because one look could not read the history; `liveness.last_look_failed` says so. A history page that outgrows the response cap is read again in half the size (down to one message), in the reconciliation and in the turn list of the session page; the turn list is read in pages (it was one unpaged read, which a long session outgrows: the page said `turn list unavailable (error)`).
- **ASK-STUCK (task #3217):** `get_execution_status` (and `get_session` when the count is above zero) may carry `pending_permission_note`, a closed sentence (no native text) when a question waits and no `pending_permission` id is offered. `interrupt_execution` now refuses the pending native requests of the run's session (reject only, at most 16, each audited as a `reply_permission` attempt and result line with `policy_rule=stop_rejects_pending`) before it aborts, also on a repeated stop; `send_prompt` refuses a leftover question of a session whose run is known here the same way. See ADR-024 A1.6.
- **OC-BIG (task #3235):** every OpenCode history read (`History`, `HistoryPage`, `Message`: watching, admission, result, `read_session_history`, the unfinished-message check, the console's timeline and turn list) is decoded as a stream: at most 64 MiB are taken from the wire, at most 8 MiB are KEPT, and what no reader uses is skipped without being held: of `info.summary` only `diffs[].file`, `additions` and `deletions` are kept (a user message whose summary holds, for a turn of many files, a patch per file with the whole file as context, no longer closes the session). A message whose kept text is over 8 MiB is the plain `UPSTREAM_FAILURE` "the session's history has a message too large to be read ...", never "upstream unavailable"; a page that is too large is read again in half the size and the walk goes back to the larger size after it.

- **OC-C2 part 1 (task #3242, ADR-038 A19 part 4):** with `workspace.opencode_in_workspaces` on, `create_session{project, harness: opencode}` makes the agent its own workspace (one OpenCode agent for each container, D266 (c)): a new workspace of the project named by a craft of the list (free among the project's live workspaces), its own copy of the repository, the agent named like the workspace, and the session is made by THAT workspace's OpenCode over the provider's endpoint (a Unix socket and a credential file). The answer is the answer of a project agent (`workspace` with `name`, `agent`, `directory` /work/<agent>[/subdir], no host path). The workspace limits (names, disk, memory) count it as one workspace; the hourly cap of create_session counts it. A `model` is checked against the configured allowlist before anything is made and is NOT kept yet (`model_note`). By root on a templated root it stays refused (`workspace_opencode_one_agent`, now saying to give `project`); without the switch it is `workspace_opencode_not_wired`. NOT yet (part 2 and later): a prompt, wait, result, interrupt, question or history of such a session through its workspace's OpenCode; D95 item 3 ends with them.

- **FIX-3248 (task #3260):** an OpenCode create that fails BEFORE the native create (no client for the workspace's OpenCode, the create slot, the hourly cap read again under it, a definite refusal of the native create) stops the workspace it made, so nothing of a failed try runs, and binds it to the idempotency key in memory: the same key takes that workspace again (started, the same name), never another; the binding ends with a success, and with a workspace that cannot be taken. After the native create, an unknown outcome keeps the workspace running and the answer names it. The answer of `create_session` for such a session carries `note`: prompts, results and questions through this Bridge come with the next part. A name is chosen and reserved under a short lock; the workspace is built outside it.

- **OC-BIG-2 (task #3247):** the history reader refuses a broken body as the old decoder did (a word that is not `null`, text or a second value after the end, a comma before `]`); a skipped value is read without recursion, so its depth never refuses a page; the words "a message too large to be read" are said only for a read that went down to ONE message (`ErrMessageTooLarge`, also an `ErrResponseTooLarge`); a page or a whole history over the bound says "too large to be read in one piece" and, for `read_session_history`, to name a smaller `limit`.
