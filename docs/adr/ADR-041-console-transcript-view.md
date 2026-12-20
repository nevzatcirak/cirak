# ADR-041: Console transcript view for Claude Code sessions

Date: 2026-12-18. Status: **ACCEPTED (D86, 2026-12-19)** (issue #117 design discussion, task #1291; accepted with every recommendation of section 8, recorded there as D86 states it). This record writes no code, changes no default and changes **no D-item**. It is a proposal for
maintainer decision: nothing in it is enabled until the maintainer answers section 8 and the slices of section 7 are merged. The design canvas ("Cirak transcript view") is
private; section 2 describes it in words so that the record stands alone. The design is Cirak's own; ideas from other products' consoles are not copied (Coder is AGPL: no text,
schema or code is taken from it).

**Relation to earlier decisions.** It builds on, and invents no API beyond: ADR-021 section 5 (the Bridge's own history store, built from the stream-json events of the runs it
drives), ADR-021 A1 section 3.3 as amended by D70 (the one reader of an admitted transcript's tail, `claudecode.ReadTail`), ADR-023 and its amendments A1/A2 (the read-only
dashboard, polling, the D34 script caps, server-rendered SVG), ADR-031 (the console gate: GET-only), ADR-035 (the worker profile, `system/init` start evidence, D81 extensions)
and ADR-040 (PROPOSED: the live tail by polling with a cursor). **It needs an ADR-031 gate amendment** (section 7, slice G0: a new session sub-path, a closed `view` word set, a bounded `q`, a per-item output route and the new script as an exact route); the console gate forwards nothing it does not name (`internal/console/gate.go`). D83 item 5 says the transcript view is the same in every mode and only its source changes; section 3 keeps that
true by putting the source behind one interface. Revised 2026-12-18 (task #1300) to fold review #1297 (two P2 and six P3); it stayed PROPOSED until D86. **Q1 would change ADR-021 A1 section 3.3** (what the Bridge may read of a transcript file) and is the first question.

## 0. Summary of the recommendations

| Question | Recommendation |
|---|---|
| Q1 read content of the JSONL | **Only for sessions Cirak runs** (worker profile and sessions driven by `send_prompt`); a terminal-run session keeps "last activity only" in this view. **But the primary source for those sessions is the Bridge's own history store, not the CLI's file** (Q4), so Q1 is needed only for what the store lacks. |
| Q1b terminal-run sessions | Show the **existing D70 `ReadTail` tail** (the recent conversation text it already gives `read_session_history`) for a terminal-run session, with **no widening** of ADR-021 A1 section 3.3. Recommendation: yes. |
| Q2 masking | Yes: the existing redaction rules on every text, every tool output capped at 4 KiB, the D34 caps kept. |
| Q3 thinking | **Never shown.** (The history store never records it; `ReadTail` already skips it.) |
| Q4 parsing and fields | In the **Bridge**, never the browser. Source order: the history store (documented stream events) first; the CLI's JSONL only for gaps, field by field, each marked UNVERIFIED with a "does not ship" outcome. The official pages say the JSONL entry format is **internal and changes between versions**. Unknown entry types are counted and shown as one neutral row, never parsed further. |
| Q5 live updates | Polling with a cursor over the existing dashboard socket (ADR-040's `GET .../tail`), **no new script beyond one page script inside the D34 caps**; filters and search are **server-side GET parameters**, not script. |
| Q6 tool output | **Not in the page.** A tool row shows name, the path for a file tool, and the outcome; the **command text and the output** (each capped at 4 KiB, redacted) are fetched **per item** by a GET route, as the ADR-031 timeline does. The alternative (outputs inside the page, `<details>`) is a new exposure and is asked, not assumed. |
| Order | T0 evidence and the **gate amendment G0** first, then the read-only model and page from the history store (T1 to T3), then the right rail (T4), live follow (T5), the JSONL reader only if Q1 and Q4 ask for it (T6). |
| Gate | The route is `/session/{harness}/{id}/transcript`; slice **G0** amends ADR-031 first (route, `view` and `q` values, output route, script pin). T1, T3, T5 depend on it. |
| Maintainer | Seven DESIGN-QUESTIONs (section 8: Q1, Q1b, Q2 to Q6), each with a recommendation. |

## 1. Context (what exists, verified against `main` `4619966`, 2026-12-18)

1. **The Bridge already keeps its own record of every run it drives.** `claudecode` history (`internal/adapters/claudecode/history.go`, ADR-021 section 5): per execution a
   `turn_start` (the prompt, the principal, a key-hash prefix), the assistant `text` and `tool_use` blocks (tool name, id, the input as text), the `tool_result` content keyed by
   `tool_use_id`, and a `turn_end` (state, row, reason, subtype, terminal reason, **denial count, `num_turns`, exit class, cost**). Every record has a timestamp. It is redacted at
   write time (`RedactionRulesVersion` 2) and bounded per record and per segment. It **never records thinking blocks**. It holds only what this Bridge ran.
2. **The console shows a compact transcript today.** `ClaudeTranscriptSource` (`internal/dashboard/source.go`, implemented over the history store in `internal/mcp/dashsource.go`)
   gives the detail page the prompts and assistant text, **newest last, with tool use and tool output dropped**, read on the HTML route only (never on the JSON poll), redacted and
   capped again by the page.
3. **The tail reader of an admitted transcript exists and is narrow** (ADR-021 A1 section 3.3 item 6, amended by D70): `claudecode.ReadTail`, read-only, one admitted file, `O_NOFOLLOW`,
   checks on the descriptor, the last 256 KiB, a line over 64 KiB or one that does not parse skipped, at most 400 records, each text redacted and capped at 8 KiB, **a tool use other
   than the question carries its name only, never its input**; thinking blocks are skipped. It serves `read_session_history` and `waiting_for_input` for a session the Bridge did not
   run. This ADR does not widen it unless Q1 is answered yes.
4. **The console polls; it does not stream.** `GET /api/state/session/<harness>/<id>` is cached 1 s with `ETag`/304; the page scripts follow D34 (ADR-023 A1.17: each script at most
   16 KiB, all at most 32 KiB, `script-src 'self'`) and tests forbid `innerHTML`, `eval`, `WebSocket`, `EventSource`, `sendBeacon` and a write method (the scan of every script is `internal/dashboard/poll_test.go:318`; the A1.6 list and the size caps are `internal/dashboard/v2s1_script_test.go:59-70`; `d34_scripts_test.go` tests the assets, the CSP and inline scripts, not that list). ADR-040 section 1 item 3 cites `d34_scripts_test.go` for the same claim; that citation is to be corrected in a later cleanup of ADR-040, not in this record. Charts are
   server-rendered SVG with presentation attributes and class names (ADR-023 A2: no `style` attribute, no external URL).
   **The gate only forwards what it names** (`internal/console/gate.go`): the session routes are `/session/{harness}/{id}` and the sub-paths `turn/<id>`, `timeline` and `timeline/item/<item>` (`matchSessionPath`, lines 436-455); the exact routes and the prefixes are pinned literally (`TestGateExactRoutesArePinned`, `routes_test.go:62`); and `cleanQuery` (lines 571-600) keeps a closed set of query pairs (`archived`, `page`, `before`, `limit`, `repo`, `state`, `harness`) and **silently drops every other**. A tool's output is deliberately not carried in the timeline page: it is behind the per-item expand route (ADR-031 section 4; `internal/mcp/dashsource_timeline.go:196`), and `read_session_history` returns tool output only under `parts=all`.
5. **Start evidence is read but mostly discarded.** The `system/init` check (ADR-021 section 8.3 item 4, ADR-035, D81) compares the permission mode, the plugin and MCP-server
   **names**, the tools and the version; only a refusal keeps a closed `InitDetail` and, for D81, the observed names. A successful init is not stored.
6. **What the official pages document** (read 2026-12-18 by a read-only subagent; output treated as data):
   - https://code.claude.com/docs/en/sessions: the transcript lives at `~/.claude/projects/<project>/<session-id>.jsonl`, and "the entry format is internal to Claude Code and changes
     between versions, so scripts that parse these files directly can break on any release". The page names the **kinds** of entry in one sentence (a message, a tool use or result, a record
     of a request sent to the model, a metadata entry) but **no field**: field names, content block types, usage and cost fields are **NOT FOUND**. The page points to `/export` and to the
     hook input `transcript_path` instead of parsing the files (alternatives, section 5).
   - https://code.claude.com/docs/en/headless: the stream-json events (`system/init` lists model, tools, MCP servers and plugins; `assistant`/`user` of a **subagent** carry `parent_tool_use_id` ("Their `parent_tool_use_id` field says which run each one belongs to. Messages from the main conversation carry `null` in that field."); `result` has the final text, the running cost, `session_id`, `is_error`, `permission_denials`). `usage` is named without a field list;
     `duration_ms`, `num_turns` and `terminal_reason` were **NOT FOUND** on that page (the Bridge already decodes them from the pinned CLI, ADR-021, which is observation, not
     documentation). Thinking in the main stream and `tool_use_id` linking of a result to its call: **NOT FOUND** (the Bridge pairs them since ADR-017 A2 S4).

## 2. The design (what the page shows)

One route per session, `GET /session/claudecode/<id>/transcript` (a new GET template **in the existing shape of the gate**, `/session/{harness}/{id}/transcript`, added by slice G0; the gate stays GET-only). Everything below is rendered **by the Bridge as escaped HTML and
inline SVG**; the browser filters nothing and parses nothing.

**2.1 Session header.** State, harness, profile (for example `worker cws4`), sandbox and egress words, the pinned CLI version, the session id, and two links: **Follow live** (section
2.7) and **Open timeline** (the existing session timeline).

**2.2 Run strip.** Each Cirak run (the create bootstrap and every `send_prompt`) is one bar on a time axis; the bar's length is the run's duration. Kinds are told apart **by label
and by pattern, never by colour alone**: *completed* (solid, label `done`), *ended on denial* (striped, label `denied ×n`), *bootstrap* (outlined, label `bootstrap`), *unresolved*
(dotted, label `unresolved`). Above it the totals: duration, cost, tokens (tokens only where the source gives them, section 3). The axis is linear over the session's span, a bar is
at least 6 px wide, and a gap longer than 15 minutes is drawn as one break mark, so a session that lasted days stays readable. Each bar is a link to its run in the transcript. **Accessibility** (ADR-023 A2 rules for a chart): the strip has a **table alternative**, present and linked (one row per run: kind, start, duration, cost, denials), each kind has a colour pair with a stated contrast and is also told apart by pattern and label, no `style` attribute, and every bar carries text for a screen reader ("run 3, denied ×2, 41 s"), so nothing depends on seeing the picture.

**2.3 Transcript grouped by run.** A **run header** (state, denial count, start, duration, cost, tokens), then in order:
- the **prompt**, with its source ("Claude Chat via CIRAK_MCP", from the principal and the key-hash prefix, never the key);
- the **assistant prose** (text blocks);
- **tool calls as one row each**: tool name and, **for the file tools only (Read, Edit, Write), the path**; **never the command text or any other tool input in the page** (Q6: the redaction sets cover few shapes, `internal/adapters/claudecode/redact.go:14-24` and `internal/dashboard/redact.go:25-34` do not match `https://user:token@host`, `--password x`, `curl -u` or `export X=...`); the row has a "show input" link to the same per-item route as the output; the outcome (exit code, duration, line count; `+`/`-` counts for an edit); the **output is not in the page**: the row has a "show output" link to a per-item GET route
  (`/session/claudecode/<id>/transcript/output/<item>`, slice G0), which answers one redacted output, or the redacted input (the command), each capped at 4 KiB, as the ADR-031 timeline does (Q6);
- **denials** (sandbox, dontAsk permission) as highlighted rows with a text label;
- **thinking: not shown** (Q3);
- **subagent (sidechain) threads collapsed** to one line each (the `parent_tool_use_id` of the stream), and, until the store keeps that id, **no tool row is drawn for a record
  written before it** (or the row says "unknown thread"; section 3);
- older runs (all but the last three) collapsed to **one line with the run header**; their body is **not in the page**: the line links to `?run=<n>`, which the server answers with that run (a link, no script, and `run` is a short digit value of the gate amendment G0).

**2.4 Filters and search.** *All, Conversation, Tools, Problems* (denials, errors, non-zero exits, listed across runs) and a text search. They are **GET parameters**
(`?view=problems&q=...`) answered by the server (Q5), so a filtered view is a link and needs no script. **They reach the dashboard only after the gate amendment G0:** `view` is a closed
word set (`all`, `conversation`, `tools`, `problems`) and `q` a bounded, character-restricted value, each read by a new `queryPolicy` of this route; today `cleanQuery` would drop both.
**Search runs over the already redacted and capped text only**, never a raw field, and shows no count or hint for a redacted span, so it cannot reveal that a secret was there.

**2.5 Right rail.** *The run at a glance*: tokens split cache/in/out, tool counts. *Changes in the session*: per file the `+`/`-` bars (a diff summary from edit tool calls, not a diff of
the disk). *Start evidence* from `system/init`: permission mode, the plugin count and whether it is within the approved set (D81), the MCP servers approved, the Cirak connector denied,
the tool count, the login kind. Each line is "not recorded" when its source is missing (section 3).

**2.6 States.** *Live run* (follow live, pausing when the reader scrolls up); *empty* (the bootstrap only); *unresolved run* (for example `EXTENSIONS_UNAPPROVED`, with the
`cirak claude extensions approve <worker>` command, D81); a **terminal-run session** shows what D70's `ReadTail` already gives (the recent conversation text, Q1b) and says in words that the full view is for sessions Cirak runs; with Q1b answered no it is "not readable" with the reason.

**2.6a Live follow and screen readers.** New entries are announced through **one polite live region** (`aria-live="polite"`, a short summary, not the text), focus never moves, and following pauses when the reader scrolls up or has focus inside the transcript.

**2.7 Phone width.** The same order, stacked: header, run strip (horizontally scrollable, bars keep their labels), the transcript, then the right rail as sections.

**2.8 Every provider.** The same page and model for every mode; only the source changes (D83 item 5): the history store and, if Q1 says yes, the admitted file on the host; streamed
by the workspace agent in a Docker or Kubernetes deployment (ADR-038; not designed here, section 9).

## 3. Sources, per element (what is documented, what is not)

The page model is built behind one read-only interface, `TranscriptModelSource` (like `ClaudeTranscriptSource`: optional, separate from `Source`, so the proof that the dashboard
cannot mutate is unchanged).

| Element | From the history store (a, recommended) | From the CLI's JSONL (b, only if Q1 and Q4) |
|---|---|---|
| Run list, state, start, end, duration, cost, denial count, exit | **yes**: `turn_start`/`turn_end` records and their timestamps | not needed |
| Prompt and its source | **yes** (`turn_start`) | the first user entry: format internal, UNVERIFIED |
| Assistant prose | **yes** (text blocks) | UNVERIFIED |
| Tool call rows: name, a summary of the input | **yes** (`tool_use` block name and input text) | UNVERIFIED |
| Tool outcome: exit code, line count | **partly**: from the `tool_result` content, by the tool's own convention; **not a documented field**, so it ships as "not recorded" unless T0 shows a stable shape | UNVERIFIED |
| Tool duration | **derivable** only from the record timestamps of a call and its result (approximate); the exact figure is not recorded | UNVERIFIED |
| Edit `+`/`-` counts | **derivable** from the edit tool's input text (old and new string); not a stored field | UNVERIFIED |
| Denials as rows | count only today; the denied tool name and reason are in the `result` event (`permission_denials`, documented) and need a new record field (T1) | not needed |
| Subagent threads | `parent_tool_use_id` (documented for subagent messages) must be kept in the record (T1); **not stored today**, and until then a store record cannot say whether a tool call is the main thread's or a subagent's | `isSidechain`-like flag: not documented |
| Tokens split cache/in/out | **not recorded today**; `result.usage` is named but its fields are **not documented** | UNVERIFIED |
| Start evidence (`system/init`) | **not stored on success today**; a new closed record of the checked facts is needed (T4) | not applicable |
| Thinking | never recorded | never read |

**Rule for records without a thread id.** The store records every `assistant` event's blocks with no `parent_tool_use_id` (subagent *text* is not forwarded by default, their tool use is). So T1 draws a **tool row only for a record written after the field exists**; an earlier record is shown as one neutral row "unknown thread" and never as the main thread's call (a mutant pins it).

**Rule for an UNVERIFIED element: "does not ship".** An element whose source field is not documented and was not observed by the T0 capture (names only, a fake or a maintainer-run
CLI, never a credential) is **left out and the row says "not recorded"**; it is never guessed and never filled from another field. A new record field (the denied tool, the
`parent_tool_use_id`, the usage counts, the init facts) is added only after T0 has observed it.

### 3.1 T0 field evidence (task #1312, D86 item 1)

Method: a **fake that replays documented shapes only** (`internal/adapters/claudecode/adr041_t0_test.go`); no live CLI capture, no file read. OBSERVED here means: an official page states the field **for the CLI's stream-json** in words, quoted verbatim below, **and** a decoder test pins how the history-store path treats it. A field named only in the Agent SDK's type reference is UNVERIFIED for the CLI (the pages read do not say that the CLI's stream-json is identical), and an UNVERIFIED field has **no decoder** (a test pins that). A maintainer-run capture on the pinned CLI is a later, separate step.

| Field | Status | Official source (quoted) | What the history-store path does today (test) |
|---|---|---|---|
| `result.total_cost_usd` | **OBSERVED** | https://code.claude.com/docs/en/headless: "the response payload includes `total_cost_usd` and a per-model cost breakdown" | stored as the turn's `cost_usd`; a `cost_usd` key (not documented) is ignored (`TestT0ResultCostIsTotalCostUSD`) |
| `result.is_error`, `result.subtype` | **OBSERVED** | headless: "`is_error` is `true`. The `subtype` field is still `"success"`." | both decoded; `subtype` stored; `is_error` independent of it (`TestT0IsErrorIsIndependentOfSubtype`) |
| `result.permission_denials` (the array) | **OBSERVED** | headless: "the final result message lists them in `permission_denials`." | **count only** is stored (`TestT0PermissionDenialsReachTheRecordAsACount`) |
| `permission_denials` entry shape (`tool_name`, `tool_use_id`, `tool_input`) | **UNVERIFIED** for the CLI: seen only in a model-extracted summary of the SDK reference, no verbatim quote obtained | Agent SDK reference (https://code.claude.com/docs/en/agent-sdk/typescript), not quoted | the decoder already reads it (ADR-021, observation of the pinned CLI, not documentation); **the denied tool as a page row does not ship** until a capture shows it (T1) |
| `parent_tool_use_id` (`null` for the main conversation) | **OBSERVED** | headless: "Their `parent_tool_use_id` field says which run each one belongs to. Messages from the main conversation carry `null` in that field." | decoded blocks are the same with `null` or an id; the record keeps it since T1 (`Record.Thread`: `main`, `sub:<id>`, or empty for a record that states none; `TestT0ParentToolUseIDIsKeptAsAThread`) |
| `system/init`: tools, MCP servers, plugins | **OBSERVED** | headless: "The `system/init` event reports session metadata including the model, tools, MCP servers, and loaded plugins." | tools, MCP and plugin **names** decoded (D81) (`TestT0InitCarriesToolsMCPAndPluginsButNotTheModel`) |
| `system/init`: model | **OBSERVED** (same sentence) | as above | **not carried today**; T4 adds it, with this test updated on purpose |
| `result.usage` (input, output, cache read and creation tokens) | **UNVERIFIED** for the CLI | named in the Agent SDK pages (https://code.claude.com/docs/en/agent-sdk/agent-loop: "All result subtypes carry `total_cost_usd`, `usage`, `num_turns`, and `session_id`"), which do not say the CLI output is identical | **no decoder**; tokens are "not recorded" (`TestT0UnverifiedFieldsHaveNoDecoder`) |
| `result.duration_ms`, `num_turns`, `terminal_reason` | **UNVERIFIED** in the docs for the CLI (SDK type reference only) | not quoted | `num_turns` and `terminal_reason` are decoded from the pinned CLI already (ADR-021, observation), `duration_ms` has no decoder; no new use is added here |
| `tool_result` block shape (`tool_use_id`, `content`, `is_error`) | **UNVERIFIED** (NOT FOUND in the pages read) | none | `tool_use_id` and `content` are read by the existing decoder (ADR-017 A2 S4); `is_error` is not |
| Bash and Edit result structure (exit code, stdout, patch) | **UNVERIFIED** (NOT FOUND in any page read) | none | **no decoder**; the outcome (exit code, line count) is "not recorded" until a capture shows a stable shape |

**Gap list: what the history store gives and what would need Q1** (without reading any real JSONL). *The store gives:* the run list with state, start, end, duration, cost, denial count and exit; the prompt and its source; assistant prose; every tool call's name and input text; the tool result's content (redacted and capped at write time). *Derivable, approximate:* a tool's duration (record timestamps), an edit's `+`/`-` counts (from the input text). *A new record field is needed (T1) and the evidence above allows it:* the thread id (`parent_tool_use_id`), and, only after a capture, the denied tool and reason; the model (T4). *Not available from the store and UNVERIFIED in the JSONL:* the token split, the exact outcome of Bash and Edit, and anything about thinking (never recorded, never shown, Q3). **So T0 shows no gap that Q1 would fill with a documented field:** every missing element is either derivable, a T1/T4 record field, or UNVERIFIED and therefore not shipped; Q1 stays "the store alone" under D86 until a maintainer-run capture says otherwise.

## 4. Threat model

- **Transcript text is untrusted** (an agent wrote it; a prompt, a file's content or a command output can be hostile). Two readers are attacked: the maintainer's browser (XSS,
  script-looking text, a link, a CSS or SVG trick) and the *next model* if the page is ever pasted back (prompt injection to the reader).
- **Every byte of transcript text is escaped** by the Go template. It is **never rendered as HTML or Markdown**, never put in an attribute without escaping, never in an `href`
  (a URL in a text stays text), never in an SVG `<text>` except escaped. If Markdown rendering is ever wanted it needs its own sanitiser and its own amendment.
- **CSP unchanged** (ADR-023 A1.0: `script-src 'self'`, no inline script, no external URL); a test fixes the response headers of the new route and forbids a `style` attribute.
- **Secrets.** The history store is redacted at write time and the page redacts and caps again (the existing rule list, best effort: it covers known credential shapes only, ADR-021
  section 5). Tool output is the largest risk: a file the agent read can hold a secret that matches no rule. Hence the 4 KiB cap (Q2), **and that a tool output and a command text are not carried in the page at all**: they are delivered only by the per-item route when the reader asks for it (Q6), the
  ADR-031 rule for the timeline. A `<details>` element would **not** do this (its content is in the response and the DOM whether or not it is opened), so it is not used for outputs.
  Masking is best effort. The tool **input** is the same class as the output: a Bash command is where a credential in a URL, a flag or an assignment lives, and the redaction rules do not know those shapes.
- **Search.** `q` matches only the redacted, capped text the page would show; a hit never reveals a redacted span and the page shows no match count over redacted text.
- **Size and cost.** A bounded page: at most 200 tool rows per run and **64 KiB of text per run (prompt, prose and tool-row summaries; tool outputs are not in it)** on the first load, older runs collapsed server-side and fetched on demand; one reader per session
  per second (single-flight); the poll never reads the store when nothing changed (304).
- **Authority.** The route is a read; it takes no guard, starts nothing and holds no lock the writer needs. The console gate (ADR-031) applies unchanged. A session the console cannot
  list is a 404, with the same body as a session that does not exist.
- **Terminal-run sessions.** What a person typed in their own terminal is theirs; the page does not display it (Q1).

## 5. Alternatives considered (short)

- **Parse the CLI's JSONL as the primary source.** Gives tokens, thinking and exact tool results in one file, but the format is declared internal and version-dependent, the file is
  hostile text, and reading it widens A1 section 3.3. Kept only as a gap-filler behind Q1 and Q4.
- **Parse in the browser** (ship the JSONL or the records to a script). Rejected: an unredacted payload in the browser, a larger script against the D34 caps, and the parsing of
  hostile text where the CSP is the only defence.
- **Render the transcript as Markdown.** Rejected for v1: needs a sanitiser, and a transcript is mostly code and logs.
- **Stream with SSE or WebSocket.** Not allowed by the D34 test; polling is enough (Q5).
- **Use `/export` or the hook's `transcript_path` instead of reading the store.** The sessions page points to both for building on session data. `/export` writes a rendered transcript for a person to read, and the hook input gives only the path of the file; neither is an interface the Bridge can parse or serve with its own redaction, and the path leads back to the internal JSONL format (Q1, Q4). Not used as a source.
- **Show the terminal itself.** Exists already (code-server, ADR-037); this view is the readable record, not a second terminal.

## 6. Invariants for every slice (a slice that breaks one is refused)

1. The route is GET only; the method set of the dashboard `Source` is unchanged (a test pins it); the new interface is read-only.
2. Every transcript-derived string passes the redaction rules and its cap, then the template's escaping; a golden test per element with a hostile string
   (`<script>`, `"><img onerror=`, `javascript:`, a very long line, a bidi override, a NUL).
3. No `style` attribute, no inline script, no external URL, no new script beyond the budget of Q5; the D34 test passes unchanged.
4. A field that is not documented or not observed ships as "not recorded" (section 3), never as a guess.
5. Thinking is never read into the model (Q3).
6. A terminal-run session is "not readable" unless Q1 says otherwise.
7. No D-item is changed; where a slice would need one, it stops with a DESIGN-QUESTION.
8. A tool output and a tool **input** (a command; for a file tool only the path may be in the row) are **never in the page response**; they are served only by the per-item route, redacted and capped (unless the maintainer answers Q6 differently).
9. The route, the `view` and `q` values, the output route and the script are named in the gate and its pin tests (G0) before any slice that uses them is merged.
10. The search reads redacted text only and shows no count over redacted spans.

## 7. Slices (one PR each; the ones that read content need an independent A or B review)

| Slice | Content | Tests |
|---|---|---|
| **T0** (evidence, no code shipped) | Observe, with names only and no credential, the shapes the page would rely on: `result.usage`, `permission_denials` entries, `parent_tool_use_id`, the tool result shape of Bash/Edit, `system/init` facts. A maintainer-run capture on the pinned CLI, or a fake that replays documented shapes; the result is a table of OBSERVED/UNVERIFIED per field in this ADR. | the table itself (section 3.1, task #1312); a decoder test per observed field (`internal/adapters/claudecode/adr041_t0_test.go`) |
| **G0** (ADR-031 amendment; a security slice, **two** independent reviews with mutants, as ADR-040 S3 and S4 and ADR-033 S5 had) | The gate learns the route `/session/{harness}/{id}/transcript` and `/session/{harness}/{id}/transcript/output/{item}` (new `matchSessionPath` cases with `idPattern` and `validItem`), a `queryPolicy` field for the transcript route (`view` in the closed word set, `run` one to three digits, `q` at most **64 bytes** (the bound of the sessions search field, `shell.go:48`) of the class `[A-Za-z0-9 ._:/-]` only, **first occurrence decides** as in `cleanQuery`, every other pair still dropped; a `q` the gate drops makes the page render **unfiltered**, so the search form carries `maxlength="64"` and a `pattern` of the same class, and the page says in one sentence "search accepts letters, digits and . _ : / - up to 64 characters"); the output route's `<item>` is `<execution_id>:<seq>` (both fit `idPattern` and `validItem`, `gate.go:420-427`), **resolved by the Bridge from its own store, never from a path in the request** (ADR-031 invariant 5), with `input` or `output` as the one fixed word after it, and the new script as an exact route in `TestGateExactRoutesArePinned`. | route templates pinned literally; `view=nope`, a non-numeric `run` and an over-long or markup `q` dropped; the output route accepts only a valid item; the old routes unchanged; the accept and refuse tables follow the pattern of `internal/console/s4_gate_test.go:25-57`; mutants: a new route not pinned, `q` unbounded, `view` open, **a doubled colon, `..` or a percent-encoded slash in the output item accepted, the first value of a repeated `view` or `q` not the one that decides** |
| **T1** (needs G0) | `TranscriptModelSource` over the history store: run model, tool rows, denials (new closed record fields only for what T0 observed), subagent collapse, the "not readable" and "empty" states. | golden pages per state; redaction and escaping of every element; hostile strings; method-set test; mutants: redaction dropped, escaping dropped, thinking passed through, a terminal-run session read in full, **a pre-field record drawn as a main-thread tool row**, a tool output carried in the page, **a command shown in the page** (a Bash row shows only its name; a file tool shows its path) |
| **T2** | The run strip (inline SVG, ADR-023 A2 rules): geometry (linear scale, 6 px minimum, 15-minute break), label and pattern per kind, links to runs, **the table alternative, the contrast pairs and the screen-reader text of section 2.2**. | geometry numbers pinned by a golden SVG; every kind distinguishable with colour removed (a test greps the pattern id and the label); the table is present and linked, every colour pair meets its stated contrast, no `style` attribute; mutants: scale off by one, break not drawn, label dropped, the table dropped |
| **T3** (needs G0) | Filters and search as GET parameters; older runs collapsed server-side; the page caps; the per-item output route. | each filter lists exactly the expected rows; a `q` with markup is escaped and bounded; **`q` finds text only in the redacted page text, never in a redacted span, and the page shows no match count over redacted text**; the caps; mutants: filter ignored, a problem row hidden, search over the raw field, an output served unredacted or over 4 KiB |
| **T4** | The right rail: tokens (only if T0 observed them), tool counts, the session's changes, and **start evidence** (a closed record of the checked `init` facts, names and counts only, written on success too). | closed vocabulary test; "not recorded" when absent; mutants: a name stored, an unapproved plugin shown as approved |
| **T5** (needs G0) | Follow live: ADR-040's `GET .../tail?after=<cursor>` reused (if ADR-040 S1 is accepted; otherwise the same shape here), one page script inside the D34 budget, **one polite live region and no focus move** (section 2.6a). | script size test; no forbidden API; pause on scroll; 304 when unchanged; back-off when hidden; the live region present and polite, focus unchanged after an update; mutants: focus moved, region assertive |
| **T7** (only if Q1b = yes) | A terminal-run session shows the D70 `ReadTail` tail in the same page (no new reader, no widening). | the sentinel of `ReadTail` unchanged; a terminal-run session never shows more than the tail; mutants: the full file read, a tool input shown |
| **T6** (only if Q1 = yes and Q4 asks for a gap) | The JSONL reader for the one field set T0 observed, as a new mode of `ReadTail`, with its own recorded-open sentinel. | the sentinel; a hostile file (FIFO, link, huge line, unknown entry types counted and shown as one row); mutants: a field outside the allowed set read |

## 8. DESIGN-QUESTIONs for the maintainer (each with a recommendation)

1. **Q1: read the content of the JSONL of a session.** Today the Bridge reads only the tail of one admitted transcript, for sessions it did not run (D70), and the conversation view
   uses its own history store. Should this view read the file's **content** (not only the tail) **for sessions Cirak runs** (worker profile and sessions driven by `send_prompt`), and
   keep terminal-run sessions at "last activity only" (Q1b asks what they show)? This changes ADR-021 A1 section 3.3. *Recommendation: yes, but only after T0 shows that the history store cannot give an
   element (tokens, exact outcomes); until then the history store alone serves the view and Q1 changes nothing.* Note the interplay: D70's tail reader for terminal-run sessions
   stays exactly as it is; this question does not widen it.
   **D86 answer:** the history store alone serves the view; JSONL content for Cirak-run sessions only if T0 shows a gap the store cannot fill (ADR-021 A1 3.3 unchanged until then).
1b. **Q1b: terminal-run sessions.** Show, for a session the maintainer ran in a terminal, the **same tail D70 already allows** (`ReadTail`: the last 256 KiB, at most 400 records, text redacted and
   capped at 8 KiB, a tool use by name only), in this page instead of "not readable"? It widens nothing in ADR-021 A1 section 3.3: it is the data `read_session_history` and the `waiting_for_input` card already
   use. *Recommendation: yes (slice T7); the sessions the maintainer watches most are terminal-run ones.*
   **D86 answer:** terminal-run sessions show the D70 `ReadTail` tail in the same page (slice T7), nothing wider.
2. **Q2: masking and caps.** Keys, tokens and e-mail addresses masked (the existing rule list, plus an e-mail rule if the maintainer wants addresses hidden: the current list has none);
   each tool output capped at 4 KiB; the D34 script caps kept. *Recommendation: yes. State plainly that masking is best effort and the cap is the real limit.*
   **D86 answer:** the existing mask rules plus an e-mail rule, each tool output capped at 4 KiB, D34 script caps kept; masking is best effort, the cap is the limit.
3. **Q3: thinking blocks.** Never shown (recommended), or collapsed behind a details element? *Recommendation: never. They are model reasoning, not record; the history store and `ReadTail` already omit them; showing them adds an exposure for no audit value.*
   **D86 answer:** thinking blocks never shown.
4. **Q4: where the parsing happens and what it relies on.** In the Bridge (never the browser). Source order: the history store, then the JSONL for gaps. The JSONL fields relied on, if
   any, are listed after T0, each OBSERVED or UNVERIFIED; **an UNVERIFIED field does not ship** (the row says "not recorded"). Unknown entry types are **counted and shown as one
   neutral row** ("N entries of a kind this version does not show"), never rendered or parsed further; a line that does not parse is skipped, as `ReadTail` does. *Recommendation: as written.*
   The official pages call the entry format internal, so a CLI upgrade can change it; the pinned-version gate (ADR-021) stays the control, and a version outside the observed one shows the page without the JSONL-derived rows.
   **D86 answer:** parsing in the Bridge; an UNVERIFIED field does not ship; unknown entry types counted as one neutral row.
5. **Q5: live updates and scripts.** Polling with a cursor over the existing socket (ADR-040 section 4.2), 1 to 2 s, 304 when unchanged, back-off when hidden; **no stream**. The page
   needs one script (follow live, pause on scroll); filters and search are server-side. *Recommendation: one script `dashboard-transcript.js` inside the D34 caps (budget: 6 KiB, so the
   sum stays under 32 KiB); if the sum would exceed 32 KiB, name the exception here rather than reaching for a stream.*
   **D86 answer:** polling with a cursor, no stream, one script `dashboard-transcript.js` within 6 KiB.
6. **Q6: tool output and tool input, in the page or on demand.** Recommended: **on demand**, one GET per output through a gate-named route, redacted and capped at 4 KiB (the rule ADR-031 chose for the timeline); the page carries
   names, the path of a file tool and outcomes only; the command text of a Bash or other tool is on demand too, because it is the same class as an output. The alternative is the output (and the command) **inside the page** (up to 200 rows of 4 KiB per run, in the response whether or not it is opened): it is a new exposure of a known class,
   like ADR-040's question 5, and would need the maintainer's decision and a size bound. *Recommendation: on demand.*
   **D86 answer:** tool output and tool/Bash input on demand through a gate-named route, never inside the page.

## 9. Consequences and limitations

- **Nothing here is built or decided.** The tables of section 3 are the honest state: most elements of the canvas can come from the history store, but tokens, the exact tool outcome,
  the denied tool's name, subagent threads and the start evidence need fields that are **not recorded today** and whose upstream shape is **not documented**; T0 must observe them
  first, and what T0 cannot observe does not ship.
- The gate amendment G0 is a prerequisite, not an option: without it no route, filter or script of this view reaches the dashboard.
- The history store holds only what this Bridge ran: a session driven before the store existed, or from another host, shows what the store has; the rest is "not recorded".
- Masking is best effort (ADR-021 section 5). The view adds a browser surface for conversation content a person with console access could already read through
  `read_session_history` (prompts, prose, tool names). **Tool output and tool input are different:** `read_session_history` returns it only under `parts=all`, and the timeline fetches it per item; this view would
  deliver them automatically (output, and the command text of every tool row) if Q6 chose the in-page alternative, which is a new exposure of a known class. With the recommended on-demand route it adds no data class unless Q1 is answered yes and T6 is built.
- **Docker and Kubernetes (D83 item 5):** in those modes the source is streamed by the workspace agent (ADR-038). This record fixes only that the page and the model do not change;
  the stream's shape, its authentication and its bounds are for the ADR-038 slice that builds the agent, **not decided here**.
- UNVERIFIED: every JSONL field name; `result.usage`; `permission_denials` entry fields; whether a tool result carries an exit code in a stable place; the `system/init` facts beyond
  those the check already reads. None of them is relied on until T0 has observed it.

## As built: T1, the transcript model and page (task #1337, D86 item 1)

`dashboard.TranscriptModelSource` (one read-only method, separate from `Source`; `mcp.dashSource` implements it over the history store only, no JSONL) and `GET /session/claudecode/<id>/transcript` on the G0 route. The model is runs (turn_start/turn_end), each with prompt, source (principal and key-hash prefix), state, duration, cost, the denial **count**, and items: prose, a tool row (the tool name; the path **only** for Read, Edit and Write; the input and the result never leave the source), one collapsed line per subagent thread, and one neutral "unknown thread" line for tool calls of records written before the thread id was kept (they are never drawn as the main thread's). New closed record field `Record.Thread` (`main`, `sub:<parent tool use id>`, empty): decoded from the stream's `parent_tool_use_id` (null is `main`, a string is `sub:`, an absent or other value is empty, never `main`), written for assistant blocks and tool results, **not** part of the `read_session_history` projection. Denied tools as rows do not ship (entry shape UNVERIFIED, section 3.1): only the count is shown. Every string is cleaned (invalid UTF-8, control, bidi and zero-width characters), redacted (the dashboard rules plus the e-mail rule, Q2), capped (8 KiB per block, 64 KiB per run, 200 rows per run, 500 runs) and then escaped by the template; no `style`, no script, no external URL. The last three runs are shown in full and older ones as one line linking `?run=<n>`; `view` and `q` are not read (T3). The states are `ok`, `empty` and `not readable` (a terminal-run session, or an unreadable or corrupt store).

Limitations: no per-session single-flight or 304 yet (T5); a session with a resolved native transcript and no store record is "not readable" (T7 shows its tail); "empty" is a listed session with no run, not a bootstrap-only run; tool outcomes, tokens and start evidence are "not recorded" (T4).

**Review fixes (#1341, task #1342).** A partial store read (`ReadResult.Partial`, older segments left out) is carried into the model and the page says "Older history was not read" and that run numbers are relative to what was read, as the timeline does; a run the 500-run trim dropped is a 404 and the kept runs keep the source's numbers. The cleaner also replaces U+2060 to U+2064, U+180E, U+FE00 to U+FE0F and the tag characters U+E0000 to U+E007F. A runner test pins that `Record.Thread` is written from the stream for assistant blocks and tool results.

**Two facts to confirm with a capture (not decided here).** (1) The path of a file-tool row is read from the tool input's `file_path`: that name is a property of the CLI's tool schema that no page read in T0 documents, so it is **UNVERIFIED** (the failure is safe: another name, or an input cut at the 4 KiB bound, gives an empty path and the row shows the tool name only). (2) The prose of a record that states **no thread** (every record written before the field existed) is shown as ordinary prose, because collapsing it would hide the main agent's text for every existing session; so a subagent's text written before the field may look like the main agent's. Only its tool calls are the neutral "unknown thread" line.

**As built (T3, task #1343).** *Per-item route:* `GET /session/claudecode/<id>/transcript/output/<execution_id>:<seq>/{input|output}` (`internal/dashboard/transcript_part.go`) answers one tool call's input (the command) or output through a second optional, read-only capability `TranscriptPartSource`, separate from `Source`. The item is checked against the gate's shape (`<execution_id>:<1 to 9 digits>`, seq at least 1, no doubled colon, dot or other byte) and the word against `input|output` **before** the Source is asked; anything else is the fixed 404. The Bridge's implementation (`internal/mcp/dashsource_transcript.go`) resolves the item from the history store only: a **main-thread `tool_use` record of that execution with that sequence number** (exactly the calls the page draws as tool rows; a subagent call, a pre-thread record, a text block or any other record is a 404), and its output is the `tool_result` of the **same execution** whose `tool_use_id` is the call's id; none is shown as "not recorded"; a store that cannot be read is a 503. The text is cleaned (the page's cleaner), redacted (the dashboard's rules, then the D86 Q2 e-mail rule) and **only then** capped at **4 KiB** on a rune boundary, with the cut said in words; the rules scan at most 64 KiB of a part, and when that bound cuts, the trailing run of non-whitespace it cut into is dropped **before** the rules run (review #1357 P2-2: a redaction that collapses an earlier long match, such as a private-key block or many e-mail addresses, moves the text after it forward, so a credential the cut split could otherwise reach the shown 4 KiB with a prefix too short for its rule); every shape the rules know without whitespace (`sk-ant-`, `ghp_`, `github_pat_`, `AKIA`, a bearer value, an e-mail address) then lies wholly before the last whitespace or wholly in the dropped run, a multi-word shape is a keyword plus such a value or a private-key block masked to the end by its unterminated rule, and a bounded text with no whitespace is dropped whole. A tool row with a sequence number links "show input" and "show output"; the page itself still carries neither. *Filters and search:* `view` (`all`, `conversation`: prompts and prose; `tools`: tool rows and the subagent and unknown-thread notes; `problems`: one line per run that ended on a denial or is `failed`, `interrupted` or `unknown`, across every run read, each with its `?run=<n>` link) and `q` are read by the page and re-checked with the gate's rules (a value outside them is answered as unfiltered, never echoed); filter links keep the search and the run, and the search form carries `maxlength="64"`, the gate's class as `pattern` and the sentence of G0. **`q` matches only the redacted, capped text the page would show**, case-insensitively, after splitting it at every redaction marker (the dashboard's `[redacted]` and the adapter's `[REDACTED]` stored at write time, compared lower-cased; review #1357 P2-1), so neither a masked value nor a marker's own word is ever a hit; the fixed notes are never hits; **no count is shown**, only the matching entries (across every run, older ones included) or "No entry matches". The page caps of T1 (200 rows and 64 KiB of text per run) apply to the filtered rows. **Limits:** tool outcomes are not recorded, so Problems lists run-level problems only (said on the page); the 64 KiB scan bound itself is a cost bound that **no test observes** (its removal changes no output; only the dropped run at the cut is tested).

## As built: T2, the run strip (task #1338)

`dashboard.RenderRunStrip([]StripRun, StripTotals) template.HTML` in `internal/dashboard/runstrip.go` is a pure renderer over a small input type (run number, start, end, kind, denial count, cost text); it reads no store and is not wired to the page yet (T1 or the desk adds the one call; the links are `#run-<n>`, the anchors T1 emits). The track is drawn at its real 1000 px width, so the 6 px minimum is 6 px. A gap over 15 minutes becomes one 16 px break mark; **at most 20 break marks are drawn** (F1348 P2-1): past that, the smallest gaps are merged and drawn to scale, so every bar and mark stays inside the axis however many runs there are. A run number of 0 or less falls back to the run's position, so the anchor stays in step with T1's numbering from 1.

Tests: the geometry is pinned by **independently computed numbers** (a hand calculation of the linear scale over the covered time), **not by a golden SVG fragment**. The colour pairs, **done `--ok`, denied `--error`, bootstrap `--info` and unresolved `--warn`, are each at least 3:1 against every surface of both themes**, tested from the stylesheet the classes really use. Each kind is told apart by label and pattern with colour removed; the table alternative is present and linked; no `style` attribute. Limits: the strip is not responsive (it scrolls sideways, section 2.7), and the SVG patterns were not looked at in a browser.

## As built: T4, the right rail and the start evidence (task #1373, D86 item 1)

The transcript page gains **one aside, "Session at a glance"**, after the runs: no new route, no script, no style attribute (the +/- bar is aria-hidden text; the counts are its text). Every string goes through the page's one path (cleaned, redacted, capped, escaped) and every number is clamped.
- **Tokens: "not recorded".** T0 marked `result.usage` UNVERIFIED, so there is no decoder, no record field and no model field for tokens; the line says so (a test checks that the rail never shows a token split).
- **Tool counts** of the **main thread**, counted in the history model from every `tool_use` record (not from the shown rows, so the 200-row cap does not change them), most called first, at most 12 shown. Tool calls of subagent threads and of records that state no thread are counted **apart** and never added to the main thread's.
- **Changes in the session**, per path: the number of edits and writes, the lines **added** and **removed** (an Edit counts the lines of `old_string` and `new_string`, a Write the lines of `content`; whole-file writes do not know what they replaced), never a line of text: the model keeps counts only (a test marshals it and looks for the planted strings). Only the main thread's Edit and Write calls count. At most 200 paths in the model (`ChangesMore` says how many were left out), 50 on the page. A call whose input was **cut at the store's 4 KiB bound** has no readable path and is counted in "N edit calls could not be counted"; a call with a path but an unreadable text is "not counted" on its row.
- **Start evidence**, a closed record `StartEvidence` on the **`turn_end`** of each run (so it is written on success as well as on a refusal, and an earlier run, or one that never reached its turn_end, shows "not recorded for this run"): the permission mode (a word of the closed set `default`, `acceptEdits`, `bypassPermissions`, `plan`, `dontAsk`, else `other`) and whether it is the required one; the login kind (`none` or `other`) and whether it held; the tool count and whether the tool set is the exact one; whether the plugin and MCP lists were reported (an absent list is "not recorded", never zero); with the D81 approved-set policy on: the plugins and servers seen, how many are outside the approved set, how many are denied connectors (the Cirak connector among them); with it off every plugin and server is outside the set; and whether every init check held. It is derived from the same checks the state machine already runs on the init event (`Machine.StartEvidence`), `cleanEvidence` closes it on every write, and it is **not** part of the `read_session_history` projection. **No plugin or server name, path, id or version is stored** (a test reflects over the struct: only the two closed-word strings, counts and flags).
- The page words a wrong fact as "not as expected" and an unapproved plugin as "outside the approved set"; it shows the evidence of the **latest run**, or of the run `?run=<n>` asks for.

**DESIGN-QUESTIONs (decisions taken, to confirm).** (1) The T4 row says "names and counts only" and its mutant is "a name stored": built as the **names of the checked facts** (words of a closed set) and counts; no plugin or server **name** is stored. (2) The T0 table says `system/init` **model** is OBSERVED and "T4 adds it": **not added here**: the model is an open string from the CLI, not a closed word, and the T4 row and section 2.5 do not list it. If it is wanted, show the model the Bridge **configured** (its own fact), or add an allowlist of model ids; the T0 test that pins "the init carries no model" is unchanged. (3) The field names of the edit inputs (`file_path`, `old_string`, `new_string`, `content`) are properties of the CLI's tool schemas that no page read in T0 documents: **UNVERIFIED**, as `file_path` already is (T1); the failure is safe (another name gives "not counted", never a wrong number). (4) A turn_end with the evidence is about 0.3 KiB larger; two runner tests that set a 400-byte record bound now set 1000.

Limitations: the changes are line counts of the edit calls, not a diff of the disk (a second edit of the same lines counts again); there is no per-run rail (the counts are of the session); tool outcomes and token counts stay "not recorded" (T0); the run strip's totals are not changed here.

**Review fixes of #1389 (task #1401).** (P2-1) The rail now says, in one line before the others, whether **every init check held** or that **the start evidence failed**, and names the failed checks in closed words (permission mode, login, directory, session id, CLI version, tool set, extension set; "an init check did not hold" when none of the recorded flags names it). To make that possible the record gained three flags, `cwd_ok`, `session_ok` and `version_ok`, so an init refused only by its directory, session id or CLI version no longer leaves every other line reading "as expected". (P3-1) An unreadable Write is counted and worded as a Write ("1 write, 1 write not counted"), an unreadable Edit as an Edit. (P3-2) The tool-name clean, redact and cap is pinned by a test with a token, markup, a bidi mark and an address. (P3-3) When the history read was partial the rail says that its counts cover only the history that was read. (P3-4) The "Changes" note says that the edits of subagent threads are not listed. The init **model** question (DESIGN-QUESTION 2 above) is not touched.

## As built: T7, the terminal tail (task #1375, D86 item 1, Q1b = yes)

A session with **no record at all in the history store and an admitted native transcript** (a terminal-run session) shows the **D70 `ReadTail` tail** in the transcript page instead of "not readable". `(*dashSource).terminalTailModel` (`internal/mcp/dashsource_transcript.go`) calls the **one existing reader**, `Server.claudeNative` (the Policy-admitted chain re-checked by `Harness.NativeTail`, then `claudecode.ReadTail`): no new reader, no new open, no widening of ADR-021 A1 section 3.3; `claudecode` and `claudewire` are unchanged, so the `ReadTail` sentinels stand. The read is the same cached, 3-second-bounded one the waiting card uses.

What leaves the Source: a text record's text; a `tool_use` as **its name only** (the question text a `tool_use` may carry is dropped here); a `tool_result` **with no text**. The model state is `terminal_tail` with `Tail` (oldest first) and `TailTruncated`. The page (`terminalTailView`) cleans, redacts (the page's rules plus the e-mail rule) and caps every text again, draws at most `MaxTailEntries` = 400 entries (the `ReadTail` record cap, pinned by a test), keeps the **newest** when the entry or the per-page byte bound is reached, drops a role or kind outside the closed sets, and says in words that it is the **terminal tail**, not the full transcript. It has no filters, no search and no per-item links.

Never this path: a session with a run in the store (no native read at all); **a store that holds records but no run start** (the read bound left the start out, or the store begins mid-run: `partial_history`, "not readable", no native read, review #1383 P2-1; the old "terminal run" label for it was wrong); an unreadable or corrupt store (stays "unreadable", the tail is not a fallback); an explicit-list session with no run (stays "empty"). A refused or failing native read, or an adapter without the capability, keeps the old "not readable, terminal run" answer.

*Review #1383 follow-up (task #1396).* P2-1 fixed as above. P3-1 pinned (a tool name is redacted, escaped and capped by the page). P3-2 pinned end to end (an explicit-list session with no record stays empty, no native read). **P3-3 deferred as moot:** a partial read with records no longer takes the tail path, and a partial read with no record at all is not expected (the newest segment is always loaded, so `Partial` comes with records), so the tail model carries no `Partial`.

*Merge with T4 (task #1415).* `main` (T4, the rail) was merged into this branch. The rail and the tail do not meet: the tail state returns from `transcriptModelView` before the rail is built, and the template draws the rail only in the runs branch, so a terminal-tail page has **no rail** even when the model carries rail counts (`TestT7TheTailPageHasNoRail`; the two guards are independent, so a mutant that builds the rail on the tail path alone changes nothing on the page, and one that also draws it is killed).
