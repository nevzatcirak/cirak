# ADR-041: Console transcript view for Claude Code sessions

Date: 2026-12-18. Status: **PROPOSED** (issue #117 design discussion, task #1291). This record writes no code, changes no default and changes **no D-item**. It is a proposal for
maintainer decision: nothing in it is enabled until the maintainer answers section 8 and the slices of section 7 are merged. The design canvas ("Cirak transcript view") is
private; section 2 describes it in words so that the record stands alone. The design is Cirak's own; ideas from other products' consoles are not copied (Coder is AGPL: no text,
schema or code is taken from it).

**Relation to earlier decisions.** It builds on, and invents no API beyond: ADR-021 section 5 (the Bridge's own history store, built from the stream-json events of the runs it
drives), ADR-021 A1 section 3.3 as amended by D70 (the one reader of an admitted transcript's tail, `claudecode.ReadTail`), ADR-023 and its amendments A1/A2 (the read-only
dashboard, polling, the D34 script caps, server-rendered SVG), ADR-031 (the console gate: GET-only), ADR-035 (the worker profile, `system/init` start evidence, D81 extensions)
and ADR-040 (PROPOSED: the live tail by polling with a cursor). D83 item 5 says the transcript view is the same in every mode and only its source changes; section 3 keeps that
true by putting the source behind one interface. **Q1 would change ADR-021 A1 section 3.3** (what the Bridge may read of a transcript file) and is the first question.

## 0. Summary of the recommendations

| Question | Recommendation |
|---|---|
| Q1 read content of the JSONL | **Only for sessions Cirak runs** (worker profile and sessions driven by `send_prompt`); a terminal-run session keeps "last activity only" in this view. **But the primary source for those sessions is the Bridge's own history store, not the CLI's file** (Q4), so Q1 is needed only for what the store lacks. |
| Q2 masking | Yes: the existing redaction rules on every text, every tool output capped at 4 KiB, the D34 caps kept. |
| Q3 thinking | **Never shown.** (The history store never records it; `ReadTail` already skips it.) |
| Q4 parsing and fields | In the **Bridge**, never the browser. Source order: the history store (documented stream events) first; the CLI's JSONL only for gaps, field by field, each marked UNVERIFIED with a "does not ship" outcome. The official pages say the JSONL entry format is **internal and changes between versions**. Unknown entry types are counted and shown as one neutral row, never parsed further. |
| Q5 live updates | Polling with a cursor over the existing dashboard socket (ADR-040's `GET .../tail`), **no new script beyond one page script inside the D34 caps**; filters and search are **server-side GET parameters**, not script. |
| Order | T0 evidence, then the read-only model and page from the history store (T1 to T3), then the right rail (T4), live follow (T5), the JSONL reader only if Q1 and Q4 ask for it (T6). |
| Maintainer | Five DESIGN-QUESTIONs (section 8), each with a recommendation. |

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
   16 KiB, all at most 32 KiB, `script-src 'self'`) and a test forbids `innerHTML`, `eval`, `WebSocket`, `EventSource`, `sendBeacon`, `POST` (`d34_scripts_test.go`). Charts are
   server-rendered SVG with presentation attributes and class names (ADR-023 A2: no `style` attribute, no external URL).
5. **Start evidence is read but mostly discarded.** The `system/init` check (ADR-021 section 8.3 item 4, ADR-035, D81) compares the permission mode, the plugin and MCP-server
   **names**, the tools and the version; only a refusal keeps a closed `InitDetail` and, for D81, the observed names. A successful init is not stored.
6. **What the official pages document** (read 2026-12-18 by a read-only subagent; output treated as data):
   - https://code.claude.com/docs/en/sessions: the transcript lives at `~/.claude/projects/<project>/<session-id>.jsonl`, and "the entry format is internal to Claude Code and changes
     between versions, so scripts that parse these files directly can break on any release". Field names, entry types, content block types, usage and cost fields: **NOT FOUND**.
   - https://code.claude.com/docs/en/headless: the stream-json events (`system/init` lists model, tools, MCP servers and plugins; `assistant`/`user` carry `parent_tool_use_id`, which
     is `null` for the main conversation; `result` has the final text, the running cost, `session_id`, `is_error`, `permission_denials`). `usage` is named without a field list;
     `duration_ms`, `num_turns` and `terminal_reason` were **NOT FOUND** on that page (the Bridge already decodes them from the pinned CLI, ADR-021, which is observation, not
     documentation). Thinking in the main stream and `tool_use_id` linking of a result to its call: **NOT FOUND** (the Bridge pairs them since ADR-017 A2 S4).

## 2. The design (what the page shows)

One route per session, `GET /sessions/claudecode/<id>/transcript` (a new GET template; the gate stays GET-only). Everything below is rendered **by the Bridge as escaped HTML and
inline SVG**; the browser filters nothing and parses nothing.

**2.1 Session header.** State, harness, profile (for example `worker cws4`), sandbox and egress words, the pinned CLI version, the session id, and two links: **Follow live** (section
2.7) and **Open timeline** (the existing session timeline).

**2.2 Run strip.** Each Cirak run (the create bootstrap and every `send_prompt`) is one bar on a time axis; the bar's length is the run's duration. Kinds are told apart **by label
and by pattern, never by colour alone**: *completed* (solid, label `done`), *ended on denial* (striped, label `denied ×n`), *bootstrap* (outlined, label `bootstrap`), *unresolved*
(dotted, label `unresolved`). Above it the totals: duration, cost, tokens (tokens only where the source gives them, section 3). The axis is linear over the session's span, a bar is
at least 6 px wide, and a gap longer than 15 minutes is drawn as one break mark, so a session that lasted days stays readable. Each bar is a link to its run in the transcript.

**2.3 Transcript grouped by run.** A **run header** (state, denial count, start, duration, cost, tokens), then in order:
- the **prompt**, with its source ("Claude Chat via CIRAK_MCP", from the principal and the key-hash prefix, never the key);
- the **assistant prose** (text blocks);
- **tool calls as one row each**: tool name, the command or path (a short, redacted summary), the outcome (exit code, duration, line count; `+`/`-` counts for an edit), and the
  output **behind a native `<details>`** (so no script);
- **denials** (sandbox, dontAsk permission) as highlighted rows with a text label;
- **thinking: not shown** (Q3);
- **subagent (sidechain) threads collapsed** to one line each (the `parent_tool_use_id` of the stream);
- older runs collapsed to one line (a native `<details>` with the run header as its summary).

**2.4 Filters and search.** *All, Conversation, Tools, Problems* (denials, errors, non-zero exits, listed across runs) and a text search. They are **GET parameters**
(`?view=problems&q=...`) answered by the server (Q5), so a filtered view is a link and needs no script.

**2.5 Right rail.** *The run at a glance*: tokens split cache/in/out, tool counts. *Changes in the session*: per file the `+`/`-` bars (a diff summary from edit tool calls, not a diff of
the disk). *Start evidence* from `system/init`: permission mode, the plugin count and whether it is within the approved set (D81), the MCP servers approved, the Cirak connector denied,
the tool count, the login kind. Each line is "not recorded" when its source is missing (section 3).

**2.6 States.** *Live run* (follow live, pausing when the reader scrolls up); *empty* (the bootstrap only); *unresolved run* (for example `EXTENSIONS_UNAPPROVED`, with the
`cirak claude extensions approve <worker>` command, D81); **not readable** for a terminal-run session (Q1: "last activity only"), with the reason in words.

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
| Subagent threads | `parent_tool_use_id` (documented) must be kept in the record (T1); not stored today | `isSidechain`-like flag: not documented |
| Tokens split cache/in/out | **not recorded today**; `result.usage` is named but its fields are **not documented** | UNVERIFIED |
| Start evidence (`system/init`) | **not stored on success today**; a new closed record of the checked facts is needed (T4) | not applicable |
| Thinking | never recorded | never read |

**Rule for an UNVERIFIED element: "does not ship".** An element whose source field is not documented and was not observed by the T0 capture (names only, a fake or a maintainer-run
CLI, never a credential) is **left out and the row says "not recorded"**; it is never guessed and never filled from another field. A new record field (the denied tool, the
`parent_tool_use_id`, the usage counts, the init facts) is added only after T0 has observed it.

## 4. Threat model

- **Transcript text is untrusted** (an agent wrote it; a prompt, a file's content or a command output can be hostile). Two readers are attacked: the maintainer's browser (XSS,
  script-looking text, a link, a CSS or SVG trick) and the *next model* if the page is ever pasted back (prompt injection to the reader).
- **Every byte of transcript text is escaped** by the Go template. It is **never rendered as HTML or Markdown**, never put in an attribute without escaping, never in an `href`
  (a URL in a text stays text), never in an SVG `<text>` except escaped. If Markdown rendering is ever wanted it needs its own sanitiser and its own amendment.
- **CSP unchanged** (ADR-023 A1.0: `script-src 'self'`, no inline script, no external URL); a test fixes the response headers of the new route and forbids a `style` attribute.
- **Secrets.** The history store is redacted at write time and the page redacts and caps again (the existing rule list, best effort: it covers known credential shapes only, ADR-021
  section 5). Tool output is the largest risk: a file the agent read can hold a secret that matches no rule. Hence the 4 KiB cap and the details-on-demand (Q2), and the statement
  that **masking is best effort**.
- **Size and cost.** A bounded page: at most 200 tool rows and 64 KiB of text per run on the first load, older runs collapsed server-side and fetched on demand; one reader per session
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

## 7. Slices (one PR each; the ones that read content need an independent A or B review)

| Slice | Content | Tests |
|---|---|---|
| **T0** (evidence, no code shipped) | Observe, with names only and no credential, the shapes the page would rely on: `result.usage`, `permission_denials` entries, `parent_tool_use_id`, the tool result shape of Bash/Edit, `system/init` facts. A maintainer-run capture on the pinned CLI, or a fake that replays documented shapes; the result is a table of OBSERVED/UNVERIFIED per field in this ADR. | the table itself; a decoder test per observed field |
| **T1** | `TranscriptModelSource` over the history store: run model, tool rows, denials (new closed record fields only for what T0 observed), subagent collapse, the "not readable" and "empty" states. | golden pages per state; redaction and escaping of every element; hostile strings; method-set test; mutants: redaction dropped, escaping dropped, thinking passed through, a terminal-run session read |
| **T2** | The run strip (inline SVG, ADR-023 A2 rules): geometry (linear scale, 6 px minimum, 15-minute break), label and pattern per kind, links to runs. | geometry numbers pinned by a golden SVG; every kind distinguishable with colour removed (a test greps the pattern id and the label); mutants: scale off by one, break not drawn, label dropped |
| **T3** | Filters and search as GET parameters; older runs collapsed server-side; the page caps. | each filter lists exactly the expected rows; a `q` with markup is escaped and bounded; the caps; mutants: filter ignored, a problem row hidden |
| **T4** | The right rail: tokens (only if T0 observed them), tool counts, the session's changes, and **start evidence** (a closed record of the checked `init` facts, names and counts only, written on success too). | closed vocabulary test; "not recorded" when absent; mutants: a name stored, an unapproved plugin shown as approved |
| **T5** | Follow live: ADR-040's `GET .../tail?after=<cursor>` reused (if ADR-040 S1 is accepted; otherwise the same shape here), one page script inside the D34 budget. | script size test; no forbidden API; pause on scroll; 304 when unchanged; back-off when hidden |
| **T6** (only if Q1 = yes and Q4 asks for a gap) | The JSONL reader for the one field set T0 observed, as a new mode of `ReadTail`, with its own recorded-open sentinel. | the sentinel; a hostile file (FIFO, link, huge line, unknown entry types counted and shown as one row); mutants: a field outside the allowed set read |

## 8. DESIGN-QUESTIONs for the maintainer (each with a recommendation)

1. **Q1: read the content of the JSONL of a session.** Today the Bridge reads only the tail of one admitted transcript, for sessions it did not run (D70), and the conversation view
   uses its own history store. Should this view read the file's **content** (not only the tail) **for sessions Cirak runs** (worker profile and sessions driven by `send_prompt`), and
   keep terminal-run sessions at "last activity only"? This changes ADR-021 A1 section 3.3. *Recommendation: yes, but only after T0 shows that the history store cannot give an
   element (tokens, exact outcomes); until then the history store alone serves the view and Q1 changes nothing.* Note the interplay: D70's tail reader for terminal-run sessions
   stays exactly as it is; this question does not widen it.
2. **Q2: masking and caps.** Keys, tokens and e-mail addresses masked (the existing rule list, plus an e-mail rule if the maintainer wants addresses hidden: the current list has none);
   each tool output capped at 4 KiB; the D34 script caps kept. *Recommendation: yes. State plainly that masking is best effort and the cap is the real limit.*
3. **Q3: thinking blocks.** Never shown (recommended), or collapsed behind a details element? *Recommendation: never. They are model reasoning, not record; the history store and `ReadTail` already omit them; showing them adds an exposure for no audit value.*
4. **Q4: where the parsing happens and what it relies on.** In the Bridge (never the browser). Source order: the history store, then the JSONL for gaps. The JSONL fields relied on, if
   any, are listed after T0, each OBSERVED or UNVERIFIED; **an UNVERIFIED field does not ship** (the row says "not recorded"). Unknown entry types are **counted and shown as one
   neutral row** ("N entries of a kind this version does not show"), never rendered or parsed further; a line that does not parse is skipped, as `ReadTail` does. *Recommendation: as written.*
   The official pages call the entry format internal, so a CLI upgrade can change it; the pinned-version gate (ADR-021) stays the control, and a version outside the observed one shows the page without the JSONL-derived rows.
5. **Q5: live updates and scripts.** Polling with a cursor over the existing socket (ADR-040 section 4.2), 1 to 2 s, 304 when unchanged, back-off when hidden; **no stream**. The page
   needs one script (follow live, pause on scroll); filters and search are server-side. *Recommendation: one script `dashboard-transcript.js` inside the D34 caps (budget: 6 KiB, so the
   sum stays under 32 KiB); if the sum would exceed 32 KiB, name the exception here rather than reaching for a stream.*

## 9. Consequences and limitations

- **Nothing here is built or decided.** The tables of section 3 are the honest state: most elements of the canvas can come from the history store, but tokens, the exact tool outcome,
  the denied tool's name, subagent threads and the start evidence need fields that are **not recorded today** and whose upstream shape is **not documented**; T0 must observe them
  first, and what T0 cannot observe does not ship.
- The history store holds only what this Bridge ran: a session driven before the store existed, or from another host, shows what the store has; the rest is "not recorded".
- Masking is best effort (ADR-021 section 5). The view adds a browser surface for conversation content a person with console access could already read through
  `read_session_history`; it does not add a data class unless Q1 is answered yes and T6 is built.
- **Docker and Kubernetes (D83 item 5):** in those modes the source is streamed by the workspace agent (ADR-038). This record fixes only that the page and the model do not change;
  the stream's shape, its authentication and its bounds are for the ADR-038 slice that builds the agent, **not decided here**.
- UNVERIFIED: every JSONL field name; `result.usage`; `permission_denials` entry fields; whether a tool result carries an exit code in a stable place; the `system/init` facts beyond
  those the check already reads. None of them is relied on until T0 has observed it.
