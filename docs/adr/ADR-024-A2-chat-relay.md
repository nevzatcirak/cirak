# ADR-024 Amendment A2: Answer harness permissions and questions from Chat (ACCEPTED, D52)

Date: 2026-12-03 (revised the same day after reviews #857 and #858, task #873, and again after the delta re-reviews #890 and #891). Status:
**ACCEPTED (D52, 2026-12-03)**. It was merged PROPOSED in #840; the maintainer accepted all five recommendations of section A2.5 (the answers are
recorded there). This is a design document: nothing is implemented, nothing is deployed and no behaviour changes until a slice of A2.4 is merged
(the implementation slices go to the rc.6 lane). Enabling `allow_once` or policy mode on a host stays a maintainer exception (D12 (b), D19). Amends [ADR-024](ADR-024-permission-relay.md) (permission relay). Written for maintainer decision **D47**
(2026-12-03): "Harness'lara gelen onaylari buradan, Chat'ten verebileceğiz; harness'a girip yapmamiza gerek olmamali. Sorular vs. de buraya
gelecek; bazen sen (Chat'teki Claude) yapacaksin, yapamiyorsan kullaniciya cikaracaksin."

**What this reverses, and what it does not.** ADR-024 as accepted keeps `CIRAK_PERMISSION_RELAY=reject_only` and `allow_once` OFF (D15 Q1: policy
mode OFF). D47 asked for the opposite for the Chat supervisor path. This amendment reverses **D15 Q1 only**, and **D52 Q1 settles that reversal**: the
maintainer accepted the design in which the Chat path may use `allow_once` under the server-enforced policy of A2.3 (class A only; class B never in the
same-user deployment), so the "policy mode OFF" line is superseded by D47/D52 once the slice that implements it (S1) is merged. Accepting the design does not
turn the policy on in any deployment: that stays the maintainer exception of D12 (b) and D19.
**D15 Q7 stays in force:** per-call claude.ai approval on `reply_permission` is REQUIRED while policy mode is enabled (recommended for `reject`); the
server-side classes and the optional `human_code` below do **not** replace it, they add to it. D52 did not supersede Q7 and made no exception to it. Enabling `allow_once` or policy mode stays a maintainer exception
(D12 (b), D19). The invariants of ADR-024 §8 and AGENTS.md are kept (no implicit native approval, no bypass of native permissions, tool output is never
authority, destructive operations need explicit approval).

**What this supersedes (every sentence listed, nothing else changes):** the ADR-024 header's "`allow_once` OFF" statement and its D15 Q1
line; §5's `policy` mode text and its "recommended starting denylist" (shell/exec and network tools: class B below replaces it); §6's and §10 S3's literal
`decided_by=chat_client` and the header's `decided_by` line, which A2.3.5 refines with the decision sources named there (`chat_agent`, `human_code`, `native`;
`human_verified=false` is unchanged and stays on every result and audit line; the exact field shape of the result is fixed in S3, with the closed set of
A2.3.5); §10's S2 and S4 rows ("not started: policy mode OFF"), replaced by slices S1 and S3 here; §12 Q1's "Decided" line; the refusal of
`CIRAK_PERMISSION_RELAY=policy` in `cmd/cirak/relay.go`. ADR-018 §5 ("never raw patterns") is **not** amended: D52 Q2 keeps Chat on the summary.

**Live trigger (2026-12-03 09:18Z).** A native OpenCode permission request left `opencode:ses_dcdff9...` in `waiting_for_permission`; Cirak could
neither answer nor clear it and OpenCode had to be restarted. Today the registered default tool can only `reject`, and only with the incarnation
source of ADR-024 A1 switched on (`CIRAK_PERMISSION_INCARNATION=observed`, default off until exercised live, A1 Q7). Part of the trigger is therefore
a deployment state, not a missing feature: see S0.

## A2.1 The limit that does not move

Cirak cannot verify that a **human** decided. A `reply_permission` call arrives from the Chat client; ADR-024 §6 labels it `decided_by=chat_client`,
`human_verified=false` on every result and audit line, and that stays true for any decision the Chat agent makes on its own. (`decided_by` itself takes
the values of A2.3.5 once S3 lands; the invariant that does not move is `human_verified=false`.)

Two attackers matter, and the live deployment joins them:

1. **The Chat agent, steered by injected text** (repository content, a web page, a tool output it read through Cirak). In scope: ADR-024 §8's threat,
   sharper under D47.
2. **The harness agent, or anything running as the same OS user.** An OpenCode agent with a shell can read the Bridge's files and call its admin socket
   and the dashboard's Unix socket. ADR-020 puts a same-UID attacker out of scope.

**The live fact that joins them:** OpenCode and Cirak run as the **same user** (`cirak`), the harness agent is the most likely injection victim (it reads
hostile repository text), and the Chat agent can drive that harness with `send_prompt` and read what it did through `read_session_history` and
`get_execution_result`. So an injected Chat agent can ask a shell-capable harness to run any command available to the user and read the output through
MCP. Any secret an operator channel shows to the user (a one-time code on the admin socket or the dashboard's Unix socket) is therefore reachable by
attacker 1 through attacker 2's shell. This amendment does not call that out of scope for the code: it **qualifies the code** (A2.3.3).

## A2.2 Facts used (read-only, official sources; accessed 2026-12-03 through a subagent; pages show versions, no dates)

OpenCode `anomalyco/opencode` tag v1.19.4 (static reading; OpenCode was not run):
- Permissions: `GET /permission` (list pending), `POST /permission/:requestID/reply` with `reply` (`once`, `always`, `reject`) and an optional
  `message` (a reject with a message becomes a `CorrectedError`), in `packages/opencode/src/server/routes/instance/httpapi/groups/permission.ts`; the
  group is described "Experimental". The older session-scoped route `POST /session/:id/permissions/:permissionID` still exists, deprecated; its
  `remember?` field in the docs is not in the source payload. Which route the docs page shows differs between fetches (one summarised fetch showed
  `POST /api/session/{sessionID}/permission/{requestID}/reply` returning 204): **UNVERIFIED**, so S0 settles the route from the pinned source, not from a page.
- Questions: a built-in `question` tool (`tool/question.ts`, parameter `questions`); service methods `ask`, `reply`, `reject`, `list`; routes
  `GET /question` (pending), `POST /question/:requestID/reply` with `answers` (ordered arrays of selected labels) and `POST /question/:requestID/reject`.
  This group is **not** marked Experimental and is absent from `server.mdx`. The `Prompt`, `Option` and `Answer` fields and the event names
  (`question.asked`, `question.replied`, `question.rejected`) are readable in the schema package at the tag; this record did not read them, so
  they are **UNVERIFIED here and S0 reads them first**.
- **A question can switch the agent.** The built-in `plan_exit` tool (`tool/plan.ts`) calls `question.ask` with a prompt that asks to switch to the
  build agent; on "Yes" it writes a user message with `agent: "build"` and the text that the plan is approved. The routing summary of ADR-030 shows
  `build edit=allow bash=allow; plan edit=deny bash=deny` (`docs/adr/ADR-030-harness-and-model-routing.md:298`). So answering that question raises the
  session from a read-only agent to one that edits and runs shell without a further permission request. **Other `question.ask` callers in the pinned
  version: UNVERIFIED** (only `plan.ts` and `question.ts` were read; S0 enumerates every one).

Claude Code CLI (`claude -p`):
- In a Manual-mode `-p` run (the default from v2.1.302) a call that needs approval "is denied unless something approves it, such as a PermissionRequest
  hook or a --permission-prompt-tool"; with stream-json the denials appear as `permission_denied` system messages and the final result lists
  `permission_denials` (headless page). The shape of a `permission_denials` entry: NOT FOUND.
- `--permission-prompt-tool mcp__<server>__<tool>` is documented in the CLI reference ("Specify an MCP tool to handle permission prompts in
  non-interactive mode"); its **output** contract is documented in the errors page (`{"behavior":"allow"}` or `{"behavior":"deny","message":...}`),
  its **input** schema is NOT FOUND. This is the gap ADR-024 §7 recorded (P6 spike).
- `AskUserQuestion` is answerable through the **Agent SDK** `canUseTool` callback (UNVERIFIED in detail); for plain `claude -p` no answer path is
  documented. `--permission-prompts none` (v2.1.259 or later) removes `AskUserQuestion` from the run; the single-user profile of ADR-021 A1 starts with
  that setting.

## A2.3 Design (one recommendation per item; alternatives listed)

### 1. Surfacing (what Chat sees)

**Recommend:** keep `pending_permission` / `pending_permission_count` in `get_execution_status` (ADR-024 §3) and add (a) a read-only tool `list_pending`
(an optional session filter only), (b) `pending_question` / `pending_question_count` next to the permission fields.
- **Scope = the caller's ACL.** `list_pending` lists only sessions the caller is admitted to (the same admission as `send_prompt` and `get_session`), never
  every session the Bridge knows.
- **Summary view by default.** Per request: `kind` (`permission`|`question`), `harness`, `session_id`, `execution_id`, the native request id
  (`permission_id` or `question_id`), `created_at`, the closed observer kind (ADR-024 §2), the **class** the server computed (A, B or C), and a **path
  class** (`inside_root`, `outside_root`, `not_a_path`); for a question, the **tool identity** that raised it (for example `plan_exit`, `question`) and the
  number of options, **not** the text. All bounded (50 entries) and labelled `untrusted: true` where any harness-derived word remains.
- **The exact target** (path, command line, URL, the question text and its options) would be shown to Chat only after an amendment of
  **ADR-018 §5 ("never raw patterns") and an answer to the deferred D15 Q2. D52 Q2 decided against it: Chat sees only the summary and ADR-018 §5 is not
  amended.** The exact target is shown on the operator channel only (A2.3.3), and Chat's role for class A is to trigger what the server already decides.
*Alternative:* extend only `get_execution_status`: smaller, but Chat must know which execution to poll. Not recommended.
Claude Code: nothing is pending (a denied call ends the turn, A2.2). Surfacing the `permission_denials` of a finished run as read-only information
(a count and the tool names) is possible once their shape is read from a real stream; it is not an answer path.

### 2. Answering (the tools)

`reply_permission(execution_id, permission_id, decision: allow_once|reject, supersedes?)` stays as ADR-024 §4, plus one optional field `human_code`
(A2.3.3, present only where that mechanism is enabled). `allow_always` is **never** exposed (the schema rejects it; `always` writes native allow rules
and auto-approves other pending requests, ADR-024 §4.1). **D15 Q7 stays in force:** every `reply_permission` call, including a class A `allow_once`,
still needs the per-call claude.ai approval; the server cannot see it, so the operator must configure it, as ADR-024 §8 already says. A new tool
`answer_question(execution_id, question_id, answers)` maps to `POST /question/:requestID/reply`; `decline_question(execution_id, question_id)` maps to
`/reject`. `answers` follows the native shape (ordered arrays of option labels) plus a bounded free-text form (at most 2 KiB, control-stripped) where the
native question allows custom text. A reply can only reach the request it was issued for: the incarnation check of ADR-024 A1/S7 (native request tied
to the execution's message and call, attribution `verified`) is **required**; a stale, resolved-elsewhere or unattributed request is refused with the
closed reasons ADR-024 §4 already has. Idempotency, attempt records and `supersedes` are ADR-024 §4.3 unchanged. `reject` is always allowed (the safe
direction); a reject sends no `message`.

### 3. Who decides (server-enforced policy, not prompt guidance)

The server classifies each request from the **live native request**, never from caller values. Configuration (S1): `CIRAK_PERMISSION_RELAY=policy` (the
existing key, today refused) and a **new** policy file `permission.policy_file` (env `CIRAK_PERMISSION_POLICY_FILE`, an absolute path, mode `0600`, owned
by the service user, read once at start, restart to change, added to the config schema and checked by `config check`). The prose-only
`BRIDGE_PERMISSION_POLICY` of ADR-024 §5 is superseded by these names.

**Default: anything not explicitly class A or B is class C, refused.**

| Class | Requests | `allow_once` from the Chat agent |
|---|---|---|
| **C: always refuse** | any path or pattern that matches a deny path (the CLI directories, the unit-secret sources, the Bridge's own files, the credential file of ADR-033); a **closed, configurable credential-like list** inside the root (`.env*`, `.git/config`, `*.pem`, `*.key`, `*.p12`, `id_*`, a test pins each); anything the Bridge cannot parse (zero patterns for a path tool, more than 8, unparseable); kind `unrecognized`; `allow_always`; **every write or edit inside the root until the maintainer decides it** | never, by anyone but the native UI (the request stays pending; Chat may `reject`) |
| **B: human-required** | any shell/exec (`bash`), network (`webfetch`, fetch tools), a write or edit outside the session's own root, git remote or push, package install, a delete tool, `external_directory`, **any wildcard** (`glob`, `grep`, a pattern with a metacharacter) | **refused in the same-user deployment, whatever the call carries.** Where the optional `human_code` is enabled (below) it is refused unless the call carries a valid code; with none: `FORBIDDEN`, reason `human_required` |
| **A: agent-eligible** | **a read or list of one concrete file or directory path** (no wildcard) whose realpath, resolved at decision time, lies **inside** the session's admitted root (a symlink that leaves the root makes it class B; `..` is refused) | allowed by policy, with the per-execution and per-hour caps of ADR-024 §5 |

Class A is **reads of concrete in-root paths only**. A write inside the root is what the harness exists to do and what an injected agent would also like
to do; the default is therefore refusal (class C) until a later maintainer decision, and S1 tests it. A wildcard cannot be class A because a symlink
inside the tree can point outside it, and OpenCode has no equivalent of Claude's `blockReadsOutsideWorkingDirectories`.

**"Delete is never automatic" and `bash`.** A delete tool kind is never class A. A `bash` call that deletes is class B like any `bash`: the policy cannot
and does not read the command text to tell `rm -rf` from `ls`, so both are gated identically, and the operator channel shows the exact command so a human
can tell them apart. Class A never includes `bash` or a delete.

**The class B channel: recommendation B1 now, `human_code` only behind a deployment gate.**
- **B1 (recommended default).** In a deployment where OpenCode runs as the same user as the Bridge, **the Chat path never approves class B.** The request is
  answered in the harness's own UI, or later by the console's approval button (item 4). This is the only option that holds against A2.1's joined attackers.
- **`human_code` (optional, S2).** A one-time code the operator reads on an operator channel and types into Chat. **It is not human-verified**
  (`human_verified=false` always). **In the same-user deployment it proves nothing:** a shell-capable harness reads the admin socket and the dashboard's Unix
  socket as the same user, and the Chat agent reads the harness's output through MCP (A2.1), so the code does not defend against the injected Chat agent
  there. It is enabled **only** in a deployment whose acceptance checklist records a **separate OS user for the harness** (the channel is then unreachable by
  the harness), and `config check` refuses `human_code` while the OpenCode listener's owner uid equals the Bridge's uid (the owner is what `init` already
  reads). **Fail closed:** an owner that cannot be determined (no lookup on the host, a closed listener, an unreadable owner) is treated as the same user and
  the mechanism is refused. Even then it proves "someone who can read the operator channel saw this request", not "a human decided".
- **Mechanics, when enabled.** A random code of 10 base32 characters from a CSPRNG; **only its SHA-256 is stored**; the code is bound to
  `(execution_id, permission_id, incarnation, digest of kind + patterns)`; 10-minute TTL, single use; compared in constant time (the ADR-031 precedent). The
  attempt counter is per request and shared with the agent, so three wrong calls would let an injected agent burn the code: after three wrong attempts the
  request is locked for 60 seconds and a new code is minted (rate-limited rotation, never an unlimited retry); the residual is an availability loss for the
  Chat path only, the native UI stays. A changed request (a different digest) invalidates its code.
- **The operator channel shows the request, not only the code.** `cirak approvals` (the admin socket, same-UID CLI) and the console page print the exact
  redacted target, the kind and the request digest next to the code, and the docs tell the operator to compare them with what Chat said: an injected agent
  can misdescribe the request, and the code alone then proves nothing about which request it approves.
- **The code is in no MCP output, audit line, log or JSON twin.** The S2 test scans every tool response **and** `read_session_history` and
  `get_execution_result` after a harness run that fetched the code; in a same-user deployment that test **fails by design**, which is why the mechanism
  is gated off there.
- *Rejected:* **(B3)** an `allow_once` marker supplied by the Chat client ("the user said yes"): exactly the unverifiable claim this ADR exists not to trust.

### 4. Console (browser approvals)

A pending approvals/questions page (GET, no write) accompanies the optional code. It needs a read of live requests and codes; to keep ADR-023 T11 (the
dashboard `Source` method set is the proof that the dashboard cannot mutate) **unchanged**, the reader is a **separate read-only interface
`ApprovalsSource`** that the dashboard takes in addition to `Source`, with its own method-set test (the pattern ADR-033 uses for `ProjectsSource`).
A one-time code on a page is a secret, so this is a **clarification of ADR-031 invariant 4** ("no secret value in pages"): the page carries
`Cache-Control: no-store`, the code is excluded from every JSON twin, from the dashboard's polling model (`/api/state`, ADR-023 A1.7) and from the journal,
and a test pins each. **Approve once / Reject buttons** need a POST with CSRF, the forward-auth identity and an audit line; ADR-031 fixes the console as
GET/HEAD only, so buttons are a **write surface that needs an amendment of ADR-031**, not a change this ADR may make. **D52 Q4: no console approve/reject
buttons; the console stays GET-only**, so the maintainer answers natively (or through the Chat path where A2.3.3 allows it). (A button posted through the gate to a socket the harness can reach as the same user has the same same-user caveat as the code.)

### 5. Audit

Every request, answer and refusal writes the existing `permission_reply` line plus the same shape for questions (`event=question_reply`): `decided_by`
(`chat_agent` for class A, `human_code` where enabled, `native` when the request was resolved elsewhere), `policy_class`, `policy_rule` (closed code),
`reason`, `attempt_id`, ids, counts. Never the prompt, the question text, the answer text, the target, the code, or any secret. A `list_pending` call writes
no mutation line (read-only), counted by the read audit of ADR-031.

### 6. Prompt-injection defence

| Threat | Control |
|---|---|
| Injected text makes the Chat agent approve a risky action | class C is never allowed; class B is refused in the same-user deployment (B1); class A is reads of concrete in-root paths, decided by the server. The decision never rests on the agent's judgement. |
| The Chat agent obtains the `human_code` through a shell-capable harness | in a same-user deployment the mechanism is **disabled** (`config check` refuses it) because the harness can read the channel and Chat can read the harness output (A2.1); it is enabled only with a separate harness user |
| Code replay, brute force, reuse for another request | one use, 10-minute TTL, bound to the request digest and the incarnation, rate-limited rotation, constant-time compare; a changed request invalidates it |
| **An injected question answer raises capability (`plan_exit`)** | a question is classified like a permission (item 7): a capability or agent-switch question, identified by **tool identity, never by text**, is human-required; the default for any unrecognised question is "leave pending"; S0 enumerates every question caller |
| An injected question answer steers the harness without raising capability | answers are length-capped and control-stripped, free text is data for the harness model and is never written to the audit line. `answer_question` carries no more authority than `send_prompt`, which the Chat client already has; an action the steered harness then takes arrives as a permission request only where the active agent's permission rules ask (the `build` agent of ADR-030 has `edit=allow bash=allow` and asks for nothing), which is why a capability or agent-switch question is QB, never QA |
| The agent approves in a loop | per-execution and per-hour caps for class A; one request per call; no bulk form |
| A stale or foreign handle | incarnation binding (A1); refusal reasons closed |
| Class widening by the target text (a `bash` command that looks like a read) | classification is by native tool kind and canonical patterns, never by parsing command text; any `bash` is class B; any wildcard is class B |
| `allow_always` | not representable in the schema; a test pins it |

### 7. Questions

**A question is classified like a permission, by the tool that raised it.** The observer records the tool identity of each pending question (the native
question request names its message and call; the tool part gives the tool name). Three classes:
- **QB, human-required:** a question raised by a **capability or agent-switch tool** (`plan_exit`, and any other the S0 enumeration finds). Chat never
  answers it alone: with class B's rule (B1 in the same-user deployment, the native UI), because answering "Yes" can move the session to an agent that edits
  and runs shell without a further permission request (A2.2). **The server refuses any `answer_question` for a QB question, not only "Yes":** the pinned
  `plan_exit` treats every answer other than "No" as approval (it checks only the first label of the first answer), so an empty or unexpected answer also
  switches the agent. `decline_question` (the `/reject` route) stays allowed to Chat for QB, as the safe direction. The tool identity of a **pending**
  question is **UNVERIFIED** over the V1 `GET /question` shape the running service uses (the V2 schema names `tool` with `messageID` and `callID`; the V1 file
  was not read): S0 reads it, and the default already covers the gap (an unattributed question is left pending, the last bullet below).
- **QA, Chat may answer:** a question raised by a tool the maintainer has put on the **allowlist of answerable question tools** (config, **default empty**),
  typically the generic `question` tool asking a clarifying choice. Guards: the server refuses an `answer_question` whose free text is empty after
  stripping, longer than 2 KiB, or that names an option label the question does not have.
- **Everything else: leave pending.** An unrecognised tool, an unattributed question, or a question the Bridge cannot tie to a tool: Chat leaves it
  pending and tells the user, who answers in the harness or, later, in the console. D47's "sometimes the Chat Claude answers, otherwise it is brought to
  the user" is exactly QA versus the rest.
*Alternative:* every question human-required: safe, but it makes the agent useless for the "which of these two do you prefer" questions D47 expects it to
settle. *Not recommended as a default, but the allowlist's default of empty reaches the same safety until the maintainer adds a tool.*

## A2.4 Slices (at most 5; each one PR, RED first, fakes only; security slices need an independent review)

| Slice | Content | Mutants (must be killed) |
|---|---|---|
| **S0** (before any policy) | Read the OpenCode schema package (`Question.Prompt`, `Answer`, event names) and **enumerate every `question.ask` caller of the pinned version** (not only `plan.ts` and `question.ts`); settle the permission route from the pinned source; turn the incarnation source on in the deployment and exercise `reject` live (A1 live acceptance). Resolves the live trigger without any `allow_once`. | n/a (evidence) |
| **S1** | Pure policy classifier (default class C; concrete in-root read only is A; wildcard, `bash`, network, outside-root write, delete tool are B; credential list, deny paths, in-root write are C), the policy file and `CIRAK_PERMISSION_POLICY_FILE` in the schema and `config check`, canonical paths and realpath at decision | class B treated as A; a wildcard classed A; a write inside the root classed A; a deny path or a credential-list entry allowed; `..` or symlink escape accepted; unparseable pattern allowed; a default of A instead of C |
| **S2** (optional, gated) | `human_code`: mint (random, stored hash), bind, TTL, single use, constant-time compare, rotation; `cirak approvals` and the console GET page with the request shown; `ApprovalsSource`; the deployment gate that refuses the mechanism for a same-user deployment; the code absent from every output including harness-run results | code in an MCP output or in a harness-run result; reuse accepted; stale digest accepted; expired code accepted; unlimited attempts; non-constant-time compare; the gate absent; the code in a JSON twin or the poll model |
| **S3** | `allow_once` for class A under the policy and (where enabled) class B with a valid code; `list_pending` (summary view, ACL scope); caps; `allow_always` unrepresentable; **a live acceptance of the first `allow_once` on a throw-away session (R5b style) before S3 is called done** | `allow_always` reachable; class B approved without a code (or at all in a same-user deployment); stale handle accepted; deny-path request allowed; `list_pending` shows another ACL's session; the exact target shown to Chat (D52 Q2) |
| **S4** | Questions: observer with tool identity, `pending_question` fields, `answer_question`, `decline_question`, the QA allowlist, the QB rule, audit | **`plan_exit` answered by Chat without a code or the native UI**; a question from an unknown tool answered; an unattributed question answered; wrong question id accepted; oversize answer accepted; answer to another session accepted |
| (S5, **NOT PLANNED**, D52 Q4) | Console POST approve/reject: the maintainer decided against console buttons; it would need an ADR-031 amendment first | n/a |

Claude Code gets no slice: A2.2 shows no documented headless answer path for `claude -p` (only the SDK `canUseTool` and an undocumented-input-schema
`--permission-prompt-tool`), and A1's profile removes `AskUserQuestion`. A spike on the SDK embedding or on the prompt-tool input schema is its own ADR.

## A2.5 Maintainer questions and the D52 answers (five; what replaced what)

All five recommendations were accepted by **D52** (maintainer, 2026-12-03, recorded in #117). The questions are kept with the answer as decided.

1. **Class B channel** (replaces the earlier Q1). **Decided (D52 Q1): B1.** In the same-user deployment the Chat path never approves class B, whatever
   the call carries. `human_code` is enabled only with a separate OS user for the harness and is never presented as human verification. **D15 Q7 stays in
   force** (D15 Q7 was not superseded and no exception was made). This answer also settles the reversal of D15 Q1 (policy mode for the Chat path) in the form
   of A2.3: class A only, class B never in a same-user deployment; whether a deployment turns it on stays D12 (b)/D19.
2. **Exact target to Chat** (replaces the earlier Q2, class A scope, which is a recommendation: reads of concrete in-root paths only, in-root writes
   refused by default). **Decided (D52 Q2): Chat sees only the summary.** No ADR-018 §5 amendment; the exact target stays on the operator channel.
3. **Questions** (replaces the earlier Q3). **Decided (D52 Q3):** questions are classified by tool identity; capability and agent-switch tools are
   human-required; the allowlist of answerable question tools is **empty by default**; an unknown question is left pending.
4. **Console buttons.** **Decided (D52 Q4): no console approve/reject buttons.** The console stays GET-only; no ADR-031 amendment; slice S5 is not planned.
5. **Claude Code and S0.** **Decided (D52 Q5): the Claude Code relay is parked; start with S0** (the live trigger: enable the incarnation source, exercise
   `reject`, enumerate the question callers; the live part is maintainer-run).

## A2.6 Limitations

Design only: no code, no live call, no test run against OpenCode or Claude. UNVERIFIED: the other `question.ask` callers of v1.19.4 (S0); the
permission route the docs page shows (S0 uses the pinned source); the `Prompt`, `Option` and `Answer` fields and the event names (readable at the tag,
not read for this record); the Claude `permission_denials` shape, the `--permission-prompt-tool` input schema and the `canUseTool` details. The
`human_code` mechanism proves possession of a code from an operator channel, not a human decision, and proves nothing in a same-user deployment (A2.1,
A2.3.3). The numbers (10 characters, 10 minutes, 3 attempts, 60 seconds, 4 KiB, 2 KiB, 50 entries) are proposals for the maintainer to adjust. This
amendment changes no accepted ADR text by itself; ADR-024's header and sections 4, 5, 6, 10 and 12 and `relay.go`'s refusal are updated by S1 (and S3 for
the result fields) to point here, the D15 Q1 "policy mode OFF" line is superseded by D47/D52, D15 Q7 stays, and ADR-018 §5 is **not** amended (D52 Q2).
