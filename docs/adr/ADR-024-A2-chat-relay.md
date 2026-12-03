# ADR-024 Amendment A2: Answer harness permissions and questions from Chat (PROPOSED, D47)

Date: 2026-12-03. Status: **PROPOSED** (design only; nothing implemented, nothing deployed, no behaviour changes). Amends
[ADR-024](ADR-024-permission-relay.md) (permission relay). Written for maintainer decision **D47** (2026-12-03): "Harness'lara
gelen onaylari buradan, Chat'ten verebileceğiz; harness'a girip yapmamiza gerek olmamali. Sorular vs. de buraya gelecek; bazen sen
(Chat'teki Claude) yapacaksin, yapamiyorsan kullaniciya cikaracaksin."

**What this reverses.** ADR-024 as accepted keeps `CIRAK_PERMISSION_RELAY=reject_only` and `allow_once` OFF (D15 Q1: policy mode OFF; its
slices S2 and S4 "not started"). D47 asks for the opposite for the Chat supervisor path. This amendment says **how** that can be done
without giving up the invariants ADR-024 §8 and AGENTS.md hold (no implicit native approval, no bypass of native permissions, tool output
is never authority, destructive operations need explicit approval). It is a proposal: acceptance is the maintainer's (D12 exception (b)
keeps `allow_once` with the maintainer).

**Live trigger (2026-12-03 09:18Z).** A native OpenCode permission request left `opencode:ses_dcdff9...` in `waiting_for_permission`;
Cirak could neither answer nor clear it and OpenCode had to be restarted. Today the registered default tool can only `reject`, and only
with the incarnation source of ADR-024 A1 switched on (`CIRAK_PERMISSION_INCARNATION=observed`, default off until exercised live, A1 Q7).
Part of the trigger is therefore a deployment state, not a missing feature: see S0.

## A2.1 The limit that does not move

Cirak cannot verify that a **human** decided. A `reply_permission` call arrives from the Chat client; ADR-024 §6 labels it
`decided_by=chat_client`, `human_verified=false` on every result and audit line, and that stays true for any decision the Chat agent
makes on its own. Two attackers matter and they are different:

1. **The Chat agent, steered by injected text** (repository content, a web page, a tool output it read through Cirak). In scope: this is
   ADR-024 §8's threat and the one D47 makes sharper. Cirak's defence is that the decision for risky requests is NOT the agent's.
2. **The harness agent itself, or anything running as the same OS user** (an OpenCode agent with a shell can read the Bridge's files,
   call its admin socket and the dashboard's Unix socket). Out of scope by ADR-020's trust boundary, and no channel inside the host can
   defeat it. Anything this amendment says about "human-only channels" holds against attacker 1 and **not** against attacker 2; the
   residual is stated, not hidden.

## A2.2 Facts used (read-only, official sources; accessed 2026-12-03 through a subagent; pages show versions, no dates)

OpenCode `anomalyco/opencode` tag v1.19.4 (static reading; OpenCode was not run):
- Permissions: `GET /permission` (list pending), `POST /permission/:requestID/reply` with `reply` (`once`, `always`, `reject`) and an optional
  `message` (a reject with a message becomes a `CorrectedError`) in `packages/opencode/src/server/routes/instance/httpapi/groups/permission.ts`;
  the route group is described "Experimental". The server docs page (`server.mdx`) documents a **different** route,
  `POST /session/:id/permissions/:permissionID` with `{ response, remember? }`; the conflict is unresolved (ADR-024 Q4 chose the first).
- Questions: a built-in `question` tool (`tool/question.ts`, parameter `questions`); service methods `ask`, `reply`, `reject`, `list`;
  routes `GET /question` (pending, all sessions), `POST /question/:requestID/reply` with `answers` (an array of selected-label arrays,
  in the order of the questions) and `POST /question/:requestID/reject`. **None of the question routes is in `server.mdx`.** The `Prompt`,
  `Option` and `Answer` fields (multiple choice, free text) and the SSE event names live in the external schema package, which was **not**
  read: UNVERIFIED, and S0 reads it before any code.

Claude Code CLI (`claude -p`):
- A call that needs approval "is denied unless something approves it, such as a PermissionRequest hook or a --permission-prompt-tool"
  (headless page); with stream-json the denials appear as `permission_denied` system messages and the final result lists
  `permission_denials` (headless page). The shape of a `permission_denials` entry: NOT FOUND.
- `--permission-prompt-tool mcp__<server>__<tool>` is documented in the CLI reference ("Specify an MCP tool to handle permission prompts in
  non-interactive mode"); the **input and output schema of that tool: NOT FOUND** in what was read (it points to the errors page, not
  reached). This is the same gap ADR-024 §7 recorded (P6 spike).
- `AskUserQuestion` is answerable through the **Agent SDK** `canUseTool` callback (input `questions` with `options`, answer
  `{behavior: "allow", updatedInput: {questions, answers}}`); for plain `claude -p` no answer path is documented. `--permission-prompts none`
  (v2.1.259 or later) removes `AskUserQuestion` from the run; the single-user profile of ADR-021 A1 starts with that setting.

## A2.3 Design (one recommendation per item; alternatives listed)

### 1. Surfacing (what Chat sees)

**Recommend:** keep `pending_permission` / `pending_permission_count` in `get_execution_status` (ADR-024 §3) and add (a) a read-only tool
`list_pending` (no input except an optional session filter): every pending native permission **and** question across admitted sessions, with
`kind` (`permission`|`question`), `harness`, `session_id`, `execution_id`, the native request id (the existing `permission_id`, or the new
`question_id`), `created_at`, the **closed** observer kind (ADR-024 §2), and the exact target as the Bridge extracted it (path, command line, URL,
or the question text with its option labels), each redacted by the dashboard's redactor, control-stripped, bounded (4 KiB per text, 50 entries), and
labelled `untrusted: true`. (b) `pending_question` / `pending_question_count` next to the permission fields.
The target text is **data for the human**, never an instruction. The handle is the existing binding (execution id + native id + incarnation,
ADR-024 §4.2 and A1), not a new secret: a handle is not authority, the checks are.
*Alternative:* only extend `get_execution_status` (no new tool): smaller, but Chat must know which execution to poll; D47's "sorular buraya gelecek"
needs a push-style list. Not recommended.
Claude Code: nothing is surfaced as pending (it has no pending state: a denied call ends the turn, A2.2). Recommend surfacing the
`permission_denials` of a finished run as read-only information (a count and the tool names) once their shape is read from a real stream
(UNVERIFIED today); it is not an answer path.

### 2. Answering (the tools)

`reply_permission(execution_id, permission_id, decision: allow_once|reject, supersedes?)` stays as ADR-024 §4, plus one optional field
`human_code` (A2.3.3). `allow_always` is **never** exposed (the schema rejects it; `always` writes native allow rules and auto-approves other pending
requests, ADR-024 §4.1). A new tool `answer_question(execution_id, question_id, answers)` maps to `POST /question/:requestID/reply`; a second form
`decline_question(execution_id, question_id)` maps to `/reject`. `answers` follows the native shape (ordered arrays of option labels) plus a bounded
free-text form (at most 2 KiB, control-stripped) where the native question allows custom text. A reply can only reach the request it was issued
for: the incarnation check of ADR-024 A1/S7 (native request tied to the execution's message and call, attribution `verified`) is **required**; a
stale, resolved-elsewhere or unattributed request is refused with the closed reasons ADR-024 §4 already has (`not_verified`,
`resolved_elsewhere_or_dropped`, ...). Idempotency, attempt records and `supersedes` are ADR-024 §4.3 unchanged. `reject` is always
allowed (the safe direction); a reject sends no `message`.

### 3. Who decides (server-enforced policy, not prompt guidance)

The server classifies each request from the **live native request**, never from caller values, with `permission.policy` (ADR-024 §5's file,
extended; mode `policy`, which D47 asks the maintainer to enable):

| Class | Requests | `allow_once` from the Chat agent |
|---|---|---|
| **C: always refuse** | any path or pattern that matches a deny path (the CLI directories, the unit-secret sources, the Bridge's own files), credential-like paths, anything the Bridge cannot parse (zero patterns for a path tool, more than 8 patterns, unparseable), kind `unrecognized`, `allow_always` | never, by anyone but the native UI (the request stays pending; Chat may `reject`) |
| **B: human-required** | any shell/exec (`bash`), network (`webfetch`, fetch tools), a write or edit outside the session's own root, git remote or push, package install, a delete (a deletion is NEVER auto: ADR-024 §5 and AGENTS.md), `external_directory` | refused **unless** the call carries a valid `human_code` (below); with no code: `FORBIDDEN`, reason `human_required` |
| **A: agent-eligible** | read, glob, grep, list of a path that canonicalizes **inside** the session's admitted root (symlinks resolved, `..` rejected) | allowed by policy, with the per-execution and per-hour caps of ADR-024 §5 |

Recommended starting set for class A: **reads only.** Writes inside the session's own root are what the harness exists to do and are what an
injected agent would also like to do; D47's text offers them as an example, so they are a maintainer question (Q2) and not in the first slice.

**The `human_code` mechanism (class B).** What Cirak can and cannot verify, precisely: it can verify that the call carries a one-time code that was
**displayed only on channels the Chat agent cannot read through MCP**; it cannot verify that the person who typed the code into Chat is the
maintainer rather than the agent relaying a code it was given. So the code proves "someone with access to an operator channel saw this exact request",
not "a human decided". Design:
- The Bridge, when it first observes a class B request, mints a code: 10 base32 characters from a CSPRNG, bound (HMAC with a startup key held in
  memory only) to `(execution_id, permission_id, incarnation, digest of kind + patterns)`, valid for 10 minutes, single use, at most 3 wrong
  attempts per request (then the code is burnt and the request stays pending for the native UI). A request that changes (a different digest) invalidates
  its code.
- The code is shown **only** (a) by `cirak approvals` over the admin socket (same-UID CLI, for the operator's terminal) and (b) on the console
  approvals page, a **GET** page behind the forward-auth identity of ADR-031 (so it needs no write surface). It is in **no** MCP output, no audit line, no log,
  no dashboard JSON, and `list_pending` says only "a code is required: run `cirak approvals` or open the console page", with the exact target text.
- The Chat agent tells the user what is being asked, quoting the target from `list_pending`; the user reads the code on the operator channel and types it
  into Chat; the agent calls `reply_permission(allow_once, human_code)`. The result and the audit line carry `decided_by=human_code`, still
  `human_verified=false` (the claim is weaker than verification and says so).
- **Residual (attacker 2, A2.1).** A harness agent running as the same user can read the code through the admin socket or the dashboard's Unix socket. The mechanism
  therefore defends against an injected **Chat** agent, not against a compromised harness. Stated in the operator docs and in the tool's
  description.

*Alternatives for class B:* **(B1)** the Chat path never approves class B: the request is answered in the harness UI or by the console's own approval button
(item 4). Strongest against attacker 1 and the least convenient (it defeats part of D47's "no need to go into the harness"); this is the safe default if the
maintainer rejects the code mechanism. **(B3)** an `allow_once` marker supplied by the Chat client ("the user said yes"): rejected, because it is
exactly the unverifiable claim this ADR exists not to trust.

### 4. Console (browser approvals)

A pending approvals/questions page (GET, no write) ships with the code mechanism above. **Approve once / Reject buttons** need a POST with CSRF, the forward-auth
identity and an audit line. ADR-031 fixes the console as GET/HEAD only (its invariants and the gate's method check), so buttons are a **write surface that
requires an amendment of ADR-031**, not a change this ADR may make; recommend deferring them to that amendment (Q4). Until then the maintainer answers natively
or through Chat with a code.

### 5. Audit

Every request, answer and refusal writes the existing `permission_reply` line plus the same shape for questions (`event=question_reply`): `decided_by`
(`chat_agent` for class A, `human_code` for class B, `native` when the request was resolved elsewhere), `policy_class`, `policy_rule` (closed code),
`reason`, `attempt_id`, ids, counts. Never the prompt, the question text, the answer text, the target, the code, or any secret. A new `list_pending` call
writes no mutation line (read-only), counted by the read audit of ADR-031.

### 6. Prompt-injection defence

| Threat | Control |
|---|---|
| Injected text makes the agent approve a risky action | class B and C are decided by the server: B needs a code the agent cannot read; C is never allowed. The decision never rests on the agent's judgement. |
| The agent reads the code from a tool output | the code is in no MCP output, audit or log; tests scan every tool response for it |
| Code replay, brute force, reuse for another request | one use, 10-minute TTL, 3 attempts, bound to the request digest and the incarnation; a changed request invalidates it |
| An injected question answer steers the harness | an answer never widens permissions (the harness still asks for each action, which is class A/B/C again); answers are length-capped and control-stripped; free text is data for the harness model; it is never written to the audit line |
| The agent approves in a loop | per-execution and per-hour caps for class A; one request per call; no bulk form |
| A stale or foreign handle | incarnation binding (A1); refusal reasons closed |
| Class widening by the target text (a `bash` command that looks like a read) | classification is by the native tool kind and canonical patterns, never by parsing command text; any `bash` is class B |
| `allow_always` | not representable in the schema; a test pins it |

### 7. Questions

The Chat agent may `answer_question` for a pending question **on its own** (class A-like), because a question reply is not a permission grant and every
risky action it leads to still arrives as a permission request. If it cannot answer (it lacks the information), it must leave the question pending and
tell the user, who answers in the harness or, later, in the console. Recommended guard: the server refuses an `answer_question` whose free text is empty
after stripping, longer than 2 KiB, or that names an option label the question does not have. *Alternative:* every question is human-required (the code
mechanism applied to questions): safe, but it makes the agent useless for the "which of these two do you prefer" questions D47 expects it to settle.

## A2.4 Slices (at most 5; each one PR, RED first, fakes only; security slices need an independent review)

| Slice | Content | Mutants (must be killed) |
|---|---|---|
| **S0** (before any policy) | Read the OpenCode schema package (`Question.Prompt`, `Answer`, event names) and settle the permission route conflict; turn the incarnation source on in the deployment and exercise `reject` live (A1 live acceptance). Resolves the live trigger without any `allow_once`. | n/a (evidence) |
| **S1** | Pure policy classifier (classes A/B/C, `permission.policy` parse, fail closed, canonical paths, deny paths) | class B treated as A; deny path allowed; `..` or symlink escape accepted; unparseable pattern allowed; delete auto-allowed |
| **S2** | `human_code`: mint, bind, TTL, single use, attempts; `cirak approvals` (admin socket) and the console GET page; the code absent from every output | code in an MCP output; reuse accepted; stale digest accepted; expired code accepted; 4th attempt accepted |
| **S3** | `allow_once` for class A and for class B with a valid code; `list_pending`; caps; `allow_always` unrepresentable | `allow_always` reachable; class B approved without a code; stale handle accepted; deny-path request allowed |
| **S4** | Questions: observer, `pending_question` fields, `answer_question`, `decline_question`, audit | wrong question id accepted; oversize answer accepted; answer to another session accepted |
| (S5, gated) | Console POST approve/reject: only after the ADR-031 amendment (Q4) | n/a |

Claude Code gets no slice: A2.2 shows no documented headless answer path for `claude -p` (only the SDK `canUseTool` and an undocumented-schema
`--permission-prompt-tool`), and A1's profile removes `AskUserQuestion`. A spike on the SDK embedding or on the prompt-tool schema is its own ADR.

## A2.5 Maintainer questions (five)

1. **Class B channel.** Accept the one-time `human_code` mechanism (recommended; defends against an injected Chat agent, not a same-UID harness) or **B1**, class B never from Chat?
2. **Class A scope.** Reads only (recommended first), or also edit/write inside the session's own root?
3. **Questions.** May the Chat agent answer questions on its own (recommended, with the caps), or is every question human-required?
4. **Console buttons.** Do you want an ADR-031 amendment to allow POST approve/reject with forward-auth identity and CSRF (needed for item 4 buttons)?
5. **Claude Code and S0.** Park Claude Code relay (recommended) and start with S0 now (the live trigger: enable the incarnation source and exercise `reject`)?

## A2.6 Limitations

Design only: no code, no live call, no test run against OpenCode or Claude. The OpenCode question schema and event names, the OpenCode route
conflict and the Claude `permission_denials` and `--permission-prompt-tool` shapes are UNVERIFIED (A2.2). The `human_code` mechanism proves possession of a
code from an operator channel, not a human decision, and does not defend against a same-UID harness agent (A2.1). The numbers (10 characters, 10 minutes,
3 attempts, 4 KiB, 2 KiB, 50 entries) are proposals for the maintainer to adjust. This amendment changes no accepted ADR text; if accepted, ADR-024's
header and sections 4, 5 and 12 are updated by S1 to point here, and the D15 Q1 "policy mode OFF" line is superseded by D47.
