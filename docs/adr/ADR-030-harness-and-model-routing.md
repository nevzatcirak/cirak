# ADR-030: harness and model routing for Chat (D42, PROPOSED)

Date: 2026-12-01. Status: **PROPOSED**. Maintainer direction **D42** (2026-12-01): “Chat, workerları
belirleyip hangisi için hangi modeli kullanacağını belirleyip bu 2 harness'ı kullanarak işleri
yaptıracak.” The maintainer chooses the worker (session), the harness and the model for the task, and
Cirak executes through its existing tools. This document writes no code; it proposes the contract and
the slices.

Binding inputs: ADR-010 (single writer), ADR-011/017/018/020 (execution, liveness, admin), ADR-012
and ADR-029 A1 (ACL and root admission), ADR-021 (Claude Code, two-user) and its A1 single-user mode
(**PROPOSED**, PR #684), ADR-029 D40 (per-user Cirak) and D41 (single-user Claude Code chosen),
ADR-022 (lifecycle `create_session`), ADR-027 (configuration) and AGENTS.md (native permissions, no
secrets as authority, no automatic replay).

## 0. Evidence base and how claims are marked

**OBSERVED** = reproduced on the live host or in the repository. **DOCUMENTED** = in an official page
or in the installed source, cited. **UNVERIFIED** = neither; the slice that must verify it is named.

The D42 finding observed on `cirak.nevzatcirak.com`: root admission discovers
`opencode:ses_dcdff9…` under `/opt/cirak/workspace/hello`; `get_harness_capabilities` reports the
primary agents `build`, `plan` and the subagents `explore`, `general`; `send_prompt` has **no**
model or agent parameter. This ADR changes exactly that last part.

Sources used here:

| Source | Used for |
| --- | --- |
| OpenCode **1.19.4** server docs: `https://github.com/anomalyco/opencode/blob/v1.19.4/packages/web/src/content/docs/server.mdx` (accessed 2026-12-01) | `GET /config/providers`, `GET /agent`, `POST /session/:id/prompt_async` body `{messageID?, model?, agent?, noReply?, system?, tools?, parts}` and `POST /session/:id/message` with the same body; 204/200 |
| OpenCode **1.19.4** SDK types: `https://github.com/anomalyco/opencode/blob/v1.19.4/packages/sdk/js/src/gen/types.gen.ts` | `SessionPromptAsyncData`/`SessionPromptData`: `model?: {providerID, modelID}`, `agent?: string` |
| OpenCode **1.19.4** `packages/opencode/src/session/prompt.ts` | `PromptInput`; `model = input.model ?? agent.model ?? lastModel(session)`; `agent = input.agent ?? defaultAgent`; the session's agent/model is updated when it changes |
| Claude Code CLI reference: `https://code.claude.com/docs/en/cli-reference` (accessed 2026-12-01) | `--model` aliases (`sonnet`, `opus`, `haiku`, `fable`) or full name; `--resume`; `--session-id`; `--agent`; `--tools`; `--safe-mode` |
| `README.md:47`, `docs/QUICKSTART.md` | the installed OpenCode is **1.19.4** (pinned) |
| `internal/adapters/opencode/client.go:259-263,306,310` | the current Bridge prompt body (`prompt_async`, `messageID`+`parts`), `/agent`, `/doc` |
| `internal/execution/manager.go:21-28,279-330` | the `Runner.Prompt` shape, the memory idempotency fingerprint (prompt only) |
| `internal/mcp/tools.go:32-36`, `internal/mcp/server.go:409-411,452-455`, `internal/mcp/audit.go:19-22,120-208` | `PromptInput`, `send_prompt`, the audit line (prompt never logged) |
| `internal/mcp/discovery.go:31-42,433-447`, `internal/mcp/claude.go:196-207` | the current capabilities (`/agent`, `/doc`; Claude static) |
| `internal/config/schema.go:73,77-83` | `harness.opencode.*`, `harness.claude.*` |
| `internal/mcp/create.go:104-111`, `internal/lifecycle` | `create_session` (OpenCode, lifecycle roots, no model/agent/prompt) |
| `internal/adapters/claudecode/argv.go:33-34,160-164`, `internal/claudewire/harness.go:29,107,183` | the Claude `--model` and the runner |

## 1. Decision summary and recommendations

| # | Question | Recommendation |
| --- | --- | --- |
| 1 | Per-prompt selection | Optional `model` and `agent` on `send_prompt`; OpenCode receives `model: {providerID, modelID}` and `agent` in the existing `POST /session/{id}/prompt_async` body (1.19.4); Claude Code receives `--model` on its resumed `-p` run. The model/agent are resolved to an **effective** pair (the default when omitted) before validation and execution. The idempotency fingerprint covers session, prompt, effective model and effective agent. The agent is OpenCode-only; the Claude `--agent` exists but is out of scope here (the D42 requirement names `--model` for Claude). |
| 2 | Allowlist and default | `harness.opencode.models`: exact `provider/model` entries, first = default. `harness.opencode.agents`: exact visible **primary** agent names, first = default. `harness.claude.models`: exact alias/full-name entries, first = default. A model/agent not in the relevant list is refused with a structured error before any native call; no free-form string reaches the harness. `cirak init` detects the OpenCode models/agents read-only and offers the lists in the summary (no new question in the common case); the Claude list is operator-supplied (the CLI documents no model list to enumerate). |
| 3 | Discovery tool | Add the allowed models/agents (and defaults, and live OpenCode cost **only when the installed server declares it**) to `get_harness_capabilities`; no new `list_models` tool. The capabilities read is already session-scoped and already makes the live `/agent` and `/doc` reads; it gains `/config/providers`. A global `list_models` is the considered alternative. |
| 4 | Worker sessions | Reuse ADR-022 `create_session` for OpenCode (lifecycle roots, no prompt/model/agent in the create); the first `send_prompt` carries the model/agent. Claude Code session creation is **out of scope until D41's single-user mode lands**; today only existing Claude sessions are usable. |
| 5 | Audit | Every `send_prompt` audit line records the **effective** model and agent (the model only for Claude); the prompt text, history, tokens and raw idempotency key are never logged. The other mutating tools have no model/agent to record. |
| 6 | Slices | Four, section 8: S1 config/detection/capabilities; S2 OpenCode per-prompt; S3 Claude per-prompt; S4 worker-session flow and contracts. Each is RED-first with a fake OpenCode server asserting the request body and a fake Claude CLI asserting the argv; the named mutants are mandatory. |

The D42 invariants are fixed: **no orchestrator runtime**, **Chat stays the supervisor**, **no background
loop**, **existing-session continuation stays the core**. Cirak adds two selection fields to an existing
tool and the lists that bound them; it does not choose workers or schedule work.

## 2. Per-prompt selection

### 2.1 OpenCode (installed 1.19.4)

The installed server accepts a per-prompt model and agent on both the synchronous and asynchronous
message routes:

- `POST /session/:id/prompt_async` (the route the Bridge already uses) with body
  `{messageID?, model?, agent?, noReply?, system?, tools?, parts}`; `model` is
  `{providerID, modelID}` and `agent` is the agent name (DOCUMENTED, OpenCode 1.19.4 server docs and
  the `SessionPromptAsyncData` type). `POST /session/:id/message` carries the same body (DOCUMENTED).
- The server resolves `model = input.model ?? agent.model ?? lastModel(session)` and
  `agent = input.agent ?? defaultAgent`; when the selection differs from the session's current
  agent/model it updates the session's selection (`prompt.ts`, 1.19.4). The selection is therefore
  **sticky** on the session until the next prompt changes it.
- The Bridge's current `Prompt` sends only `messageID` and `parts`
  (`internal/adapters/opencode/client.go:259-263`). The change is additive to that exact body; the
  `messageID` correlation and the 204 response handling are unchanged.

**Effective selection.** `send_prompt` resolves the model/agent as follows, in this order: the request's
`model`/`agent` if present; otherwise the first entry of the configured list. The Bridge **always sends
the effective model and agent** on the prompt (even when they equal the defaults), so a session whose
sticky model/agent is outside the allowlist cannot be used to escape the list. The session's selection
may still be updated by the native server; the next Bridge prompt re-sends the effective pair.

**Agent scope.** The `agent` selects the native primary agent for that session. The `harness.opencode.agents`
allowlist is restricted to visible **primary** agents (`mode` `primary` or `all`, not `hidden`); a
subagent (`mode: subagent`) is not selectable as the session's agent because it is the native agent's
delegation target, not a prompt entry point. The `get_harness_capabilities` report already separates
`primary_agents` and `subagents`; the new allowlist uses the same split.

### 2.2 Claude Code

- The CLI accepts `--model <alias|full name>` (`sonnet`, `opus`, `haiku`, `fable`, or a full model
  name) for the current session (DOCUMENTED, Claude Code CLI reference, 2026-12-01); the Bridge already
  passes `--model c.Model` in the fixed argv (`internal/adapters/claudecode/argv.go:160-164`) and
  validates the name with `modelPattern = ^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`.
- The per-prompt model is passed to the Claude runner for the one resumed `-p` run; the current
  `claudewire.Harness`/`runner.Config` carries a single `Model` and the `Executor` uses it
  (`internal/claudewire/harness.go:29,107,183`; `internal/adapters/claudecode/runner/run.go:380`). The
  slice threads an optional per-run model through that path; no other argv value changes.
- The Claude **agent** is **not** part of this ADR. The CLI has `--agent` (DOCUMENTED), but the D42
  requirement names only `--model` for Claude and the single-user Claude security design (ADR-021 A1)
  does not define an agent allowlist. A `send_prompt` with `agent` for a `claudecode:` session is
  refused (`AGENT_NOT_ALLOWED`/`INVALID_INPUT`); it never reaches the CLI.
- The model names accepted by the installed CLI version are **UNVERIFIED** (the A1's Q3; the CLI
  reference documents aliases, but the pinned 2.1.325's exact accepted set was not probed). The
  allowlist is operator-supplied exact strings; the `init` does not invent names.

### 2.3 Idempotency and replay

The execution manager keys a submission by `session + "\x00" + idempotency_key` and fingerprints only
the prompt today (`internal/execution/manager.go:279-330`). The fingerprint becomes
`sha256(prompt || "\x00" || effectiveModel || "\x00" || effectiveAgent)` (the Claude agent is empty);
the key stays the caller's opaque value. Consequences:

- the same key + same session + same prompt + same effective model/agent returns the recorded execution
  (no new native call);
- the same key with a different model/agent is `IDEMPOTENCY_CONFLICT` and submits nothing;
- the model/agent resolution happens before the key is reserved, so a refused model/agent never reserves
  the key or writes a native message.

## 3. Allowlist and default

### 3.1 Configuration

| Key | Env | Meaning |
| --- | --- | --- |
| `harness.opencode.models` | `CIRAK_OPENCODE_MODELS` | exact `provider/model` strings; first = default; at least one when the OpenCode adapter is enabled |
| `harness.opencode.agents` | `CIRAK_OPENCODE_AGENTS` | exact visible primary agent names; first = default; at least one when the OpenCode adapter is enabled |
| `harness.claude.models` | `CIRAK_CLAUDE_MODELS` | exact Claude Code alias/full-name strings; first = default; at least one when the Claude adapter is enabled |
| `harness.claude.model` (existing, ADR-021/027) | `CIRAK_CLAUDE_MODEL` | the existing single model: in two-user mode it must appear in `harness.claude.models`; in the A1 single-user mode (PROPOSED) it is optional and, when present, must appear in the list. The first list entry is the default when it is absent or when `send_prompt` omits the model. |

All are `Guarded` like their neighbours. The new env names use the `CIRAK_` prefix so they are not
confused with OpenCode's own `OPENCODE_*` server variables. The `config check`:

- validates each list entry's syntax (OpenCode: split at the first `/`, non-empty provider and model —
  the model ID may contain further `/`; no whitespace/control; Claude: the existing `modelPattern`) and
  rejects duplicates;
- requires a non-empty list for an enabled adapter; an empty list is a refusal, not “no restriction”;
- requires `harness.claude.model`, when set, to be one of the Claude entries;
- cannot verify that an OpenCode model/agent exists on the live server (the check is offline); the
  `init` detection and the runtime refusal cover that (below);
- refuses a model/agent that the `send_prompt` path would reject, so a config cannot be accepted and
  then fail at every prompt.

A `send_prompt` model/agent not in the list is refused before any native call with a structured error
(`MODEL_NOT_ALLOWED` / `AGENT_NOT_ALLOWED`, additive to the existing `execution.Error` code set; the
audit line records the code and the validated/attempted value, never the prompt). No free-form model or
agent string reaches OpenCode or Claude.

### 3.2 `cirak init` detection (OpenCode)

After the existing OpenCode selection/authentication, `init` may read, read-only:

- `GET /config/providers` — the installed server's providers and default models; the response is
  `{providers: Provider[], default: {[key: string]: string}}` (DOCUMENTED, OpenCode 1.19.4 server docs);
- `GET /agent` — the same inventory `get_harness_capabilities` already uses (DOCUMENTED).

The summary gains one line per harness, for example:

```
opencode    2 models (provider/a default, provider/b), 2 agents (build default, plan)
claude      2 models configured (sonnet default, opus)
```

The common case asks **no new question**: the detected OpenCode models/agents are written as the lists
with the server's default first; the operator can edit the file. If the live server is unreachable or
`/config/providers` is not available, `init` reports the models/agents as UNVERIFIED and writes no new
list (the existing config is kept); the `config check` then refuses a missing list only when the adapter
is enabled, with a message that names the flag/URL to fix. The existing-config replacement question
(R2-5) runs first, as it does today.

The **Claude** list is not detected: the CLI does not document a machine-readable model list and the
A1's Q3 forbids inventing names. `init` reports the configured list, or `none configured`; the operator
supplies the exact strings. A `--claude`-style explicit flag is not needed for the list; it is the A1's
enabling gate for the mode, not this ADR.

### 3.3 Defaults and cost/latency

The first list entry is the default for both harnesses; `send_prompt` without a model/agent uses it and
the bridge sends it explicitly. Cost and latency are **never invented**: OpenCode model metadata may
carry cost, and it is exposed only when the installed `/config/providers` response carries it; Claude
Code declares no such data, so none is reported. The audit and the capabilities evidence label the
source (`live /config/providers`, `configuration`).

## 4. Discovery surface

**Recommendation: extend `get_harness_capabilities`; do not add a second discovery tool in this ADR.**

- The tool is already session-scoped and already performs the live `/agent` and `/doc` reads
  (`internal/mcp/discovery.go:31-42,433-447`); it gains `/config/providers` for the OpenCode models.
- New fields: `allowed_models`, `allowed_agents`, `default_model`, `default_agent`, and an optional
  `models` list with `id`/`provider`/`default`/`cost` **only when the server declares cost**. The
  existing `PrimaryAgents`/`Subagents` stay; the Claude block gains `models`/`default_model` from the
  configured list and no cost/latency.
- The `evidence` string names the live/config source; a `/config/providers` or `/agent` failure makes
  the fields `unknown` (the rest of the capabilities still answer), never a fabricated list.
- The `workspace-bound` refusal (a session whose native instance is not reachable by directory) is
  unchanged; the new reads use the same directory-scoped client.

The considered alternative is a new global `list_models` tool with a `harness` input. It would help a
pre-session choice, but the Chat already has to list/find a session (or create one) before it can send;
the session-scoped capabilities therefore cover the D42 flow without a second discovery contract. If
the maintainer wants a pre-session global view later, it is an additive tool, not a change to
`send_prompt`.

## 5. Worker sessions

**Recommendation: reuse ADR-022 `create_session` for OpenCode; Claude creation waits for D41.**

- `create_session` already creates one OpenCode session under a lifecycle root, is idempotent, and
  accepts only `root`, `subdirectory`, `title` and `idempotency_key` — no prompt, model, agent,
  permission, parent or workspace (`internal/mcp/create.go:104-111`; the generated schema rejects the
  others). That stays. The model/agent are chosen on the **first `send_prompt`** of the new session,
  which is the same path as an existing session.
- The Chat flow for a new task is therefore:
  1. `find_sessions`/`list_catalog` for an existing session (the core path), or
     `create_session` under an allowed lifecycle root when a fresh worker is wanted;
  2. `get_harness_capabilities` for the chosen session — models/agents, defaults, live evidence;
  3. `send_prompt` with the task, the selected model and (OpenCode) the selected agent;
  4. read `get_execution_status`/`get_execution_result`; continue the same session for follow-ups.
- A **Claude Code session cannot be created** today: ADR-021 has no creation path, the A1 single-user
  mode (PROPOSED, D41) lists `--session-id` as out of scope, and the existing Claude sessions are the
  only usable ones (`claudecode:` IDs from the operator list/root admission once A1 lands). The ADR
  records this dependency explicitly. A future per-harness creation can add a `harness` field and a
  Claude path; it is not part of this proposal.
- The Bridge never runs an orchestration loop, never queues a second prompt, and never chooses the
  worker or the model on its own. The Chat is the supervisor; the existing-session continuation and the
  one-shot `send_prompt` remain the core; `create_session` is the optional fresh-worker entry it already
  is.

## 6. Audit

`send_prompt` already writes exactly one audit line per call outcome and never logs the prompt, history,
tokens, headers or the raw idempotency key (`internal/mcp/audit.go:19-22,137-208`). The line gains:

- `model` — the **effective** model (OpenCode `provider/model`, Claude the exact model string);
- `agent` — the effective OpenCode agent (omitted for Claude and for a prompt without an agent);
- the existing `harness`/`session_id`/`execution_id`/`idem` tag/`outcome`/`principal`/`admitted_by`.

Rationale: the effective values are the ones that actually ran; the request may have omitted them and
used the defaults. A refused `send_prompt` (unlisted model/agent) records the attempted value only if it
passes the syntax check and the error code; the prompt is never in the line. The other mutating tools
have no model/agent to record: `interrupt_execution`, `reply_permission`, `create_session`, the archive
tools, and the permission reply are unchanged. A replay logs the same effective values and `outcome=replay`.

## 7. Security and invariants

- **The allowlist is the authority for selection, not the model's or agent's own claims.** A
  prompt-injected session can ask for any string, but only a configured model/agent reaches the
  harness. The agent can change the native tool/permission set, so an unlisted agent is refused even
  though the server might accept it; the OpenCode agent list is restricted to visible primaries, and
  the native subagents remain the primary agent's delegation, not a per-prompt choice.
- **The effective pair is sent explicitly.** A session's sticky model/agent (OpenCode updates it on
  each prompt, `prompt.ts` 1.19.4) cannot leave the allowlist through `send_prompt`; the next prompt
  re-applies the configured/requested pair.
- **No authority from a model or agent.** The model/agent never widens the ACL, the roots, the writer
  lock, the native permission prompts or the Claude tool profile. The OpenCode agent's own native
  configuration still applies and Cirak never approves a native permission prompt; the Claude adapter
  keeps `--tools Read,Glob,Grep`, `--disallowedTools mcp__*`, `--permission-mode default`,
  `--permission-prompts none` and the A1's single-user controls (when D41 lands).
- **No secrets and no prompt in audit.** The model/agent are the only new audit fields; the prompt,
  transcript, token, provider key and raw key stay out. `/config/providers` is a read-only GET; the
  Bridge never reads OpenCode's provider credentials.
- **Cost is an operator decision.** The allowlist bounds which models can be used; the audit records
  the effective model; cost hints are shown only when the harness declares them. A prompt injection
  cannot select an unlisted expensive model.
- **Isolation is unchanged.** D40's per-user config/state/token/socket and the D41/A1 single-user
  Claude controls are not modified; this ADR only adds a selection field and its bounds. The two-user
  Claude mode and the OpenCode adapter's existing read-only tool profile are unchanged.
- **No orchestrator, no background loop, no automatic replay.** The Chat selects and calls; the Bridge
  validates, records and executes one prompt at a time under the existing single-writer rules. A
  worker's session remains the unit of continuation.

## 8. Slices (four; RED first; fake OpenCode server and fake Claude CLI; no network, no real login)

The fake OpenCode server asserts the exact `prompt_async` body (`model.providerID`, `model.modelID`,
`agent`, `messageID`, `parts`) and the `/config/providers`/`/agent` responses; the fake Claude CLI
records the exact argv and environment. No slice touches OpenCode itself, the network, a real login,
`~/.claude` or a provider key.

- **S1 — config, detection, capabilities.** The new keys and `config check`; `init`'s read-only
  `/config/providers` + `/agent` detection and the summary (no new question); the
  `get_harness_capabilities` fields (allowed/default/live/cost only if declared); the Claude configured
  list; the `harness.claude.model` relationship. RED/GREEN: the lists parse and refuse duplicates/empty/
  invalid; a non-listed entry is refused; the default is the first; the init summary golden; a missing
  `/config/providers` is UNVERIFIED, not a failure; the capabilities include the live agents/models and
  no invented cost. Mutants: free-form/unlisted accepted; default not first; hidden agent included;
  cost invented without a declaration; config accepted but unlisted; init writes a fabricated list.
- **S2 — OpenCode per-prompt selection.** `PromptInput.model/agent`; the manager/`Runner.Prompt`
  signature; `opencode.Client.Prompt` adds the model/agent to the existing body; the allowlist/default/
  effective; the idempotency fingerprint; the audit line. RED/GREEN: the fake body equals the expected
  body; an unlisted model/agent is refused before any prompt; the default is sent explicitly; the same
  key with a different model is `IDEMPOTENCY_CONFLICT`; the effective values are audited and the prompt
  is not. Mutants: a free-form model passes; an unlisted model reaches the harness; the idempotency
  fingerprint ignores the model; the default is not sent; the agent is not validated; the prompt appears
  in the audit.
- **S3 — Claude per-prompt model.** The `PromptInput.model` for `claudecode:`; the `agent` refused; the
  runner/`ArgvConfig`/`Executor` carries the per-run model; the `--model` argv value; the allowlist/
  default; the idempotency; the audit. RED/GREEN: the fake Claude argv has exactly `--model <entry>`;
  an unlisted model is refused; the default is used when omitted; the Claude agent is refused; the same
  key with a different model conflicts; the audit has the model and no prompt. Mutants: an unlisted
  model reaches the CLI; the model is not in argv; the idempotency ignores it; the Claude agent is
  accepted; the audit logs the prompt.
- **S4 — worker-session flow and contracts.** `create_session` stays OpenCode-only with no model/agent/
  prompt; the Chat flow (find/create → capabilities → send with model/agent → result/history) is the
  documented flow; the Claude-creation dependency on D41/A1 is stated; the contracts/CONTRACTS,
  QUICKSTART and the ADR cross-links are updated. RED/GREEN: `create_session` rejects model/agent and a
  prompt; the new-session fake flow sends the selected model/agent on the first prompt; an existing
  session continues with a different model/agent; a Claude creation is refused with a clear dependency
  message; the audit covers both. Mutants: `create_session` accepts a model; a Claude creation is
  accepted before D41; a new-session prompt ignores the selected model; the flow bypasses the
  capabilities.

Order: S1 → S2 and S3 (independent) → S4. No slice changes the two-user Claude mode, the OpenCode MCP
tool contract, the existing-session continuation, or the D40/A1 security controls.

## 9. Alternatives

- **Free-form model/agent.** Rejected: a prompt-injected session could select an unknown or expensive
  provider/model or an agent with a wider native tool set; the allowlist will be the only way.
- **A Bridge-side orchestrator/queue.** Rejected: the D42 keeps Chat as the supervisor; a Bridge queue
  would add a background loop, a second scheduling authority and a replay problem that the single-shot
  `send_prompt` and the existing single-writer rules avoid.
- **A new per-harness `create_session`.** Rejected for now: ADR-022 `create_session` already creates
  OpenCode sessions under lifecycle roots, and Claude creation depends on D41/A1; the fresh-worker path
  can be added later as an additive field.
- **A new global `list_models`.** Deferred: `get_harness_capabilities` is session-scoped and already
  does the live reads; a pre-session view is an additive future tool.
- **`POST /session/:id/message` (sync) instead of `prompt_async`.** Rejected: the Bridge executes one
  asynchronous prompt and correlates via `messageID`; `prompt_async` is the current path and takes the
  same model/agent body. The sync route remains an OpenCode capability, not the Bridge's execution
  contract.
- **Model/agent on `create_session`.** Rejected: the create tool's contract is intentionally bare
  (ADR-022), the model/agent are a send-time choice, and the first send already carries them.
- **Claude `--agent` per prompt.** Out of scope: the D42 names `--model` for Claude; the A1 single-user
  design has no agent allowlist; a future ADR can add it with its own security review.
- **`/session/:id/command` or a native model-switch endpoint.** Not used: the prompt body is the
  documented per-message selection in 1.19.4; the Bridge keeps one execution contract.

## 10. Consequences and residual risks

- The allowlist and the explicit effective selection make routing auditable and bounded, but the
  operator must maintain the lists when providers/models/agents change; the `init` detection and the
  runtime refusal keep the failure visible.
- The OpenCode model/agent availability is a live property; a listed model can disappear or a listed
  agent can be renamed between `init` and a prompt. The Bridge refuses before the native call when the
  config is wrong and surfaces the native 4xx when the live server disagrees; `get_harness_capabilities`
  is the truthful live view. The exact live list on the host is UNVERIFIED until S1/S2 run there.
- The Claude model aliases/full names accepted by the installed 2.1.325 are UNVERIFIED; the operator
  list is exact and the `--model` argv is pinned. A wrong entry is refused/ends the run; it cannot widen
  the tool profile.
- The OpenCode session's sticky model/agent is intentionally overridden by the effective pair on each
  Bridge prompt; an interactive human changing the session's model in the TUI is reset on the next
  Bridge prompt. That is the price of the allowlist; the audit shows the effective model.
- The model/agent fields are additive to `send_prompt`, `get_harness_capabilities` and the audit; an
  existing client that omits them keeps today's behavior (the configured default, or the existing
  single Claude model as the first list entry). There is no native write on a refused selection.
- Claude Code session creation remains unavailable until D41/A1 lands; the Chat uses existing Claude
  sessions. A worker that needs a new Claude session is a D41 follow-up, not a hidden capability of this
  ADR.

## 11. Maintainer questions (each with a recommendation)

1. **Agent allowlist.** Require `harness.opencode.agents` (exact visible primary names, first default)
   and detect it at `init`, or accept any agent the live `/agent` returns? **Recommend the exact
   config list**: it is stable, auditable and least-privilege; `init` detects the visible primary agents
   and offers them; native subagents remain the primary agent's delegation.
2. **Default model/agent.** Use the first configured entry as the default and always send it, or defer
   to the OpenCode server's current/default model when the prompt omits one? **Recommend the first
   configured entry, sent explicitly** (the server's default may change outside the allowlist; `init`
   puts the server's current default first; the audit is the effective value).
3. **Claude model list.** Keep `harness.claude.models` operator-only exact strings, or have `init`
   attempt to enumerate the CLI? **Recommend operator-only**: the CLI documents aliases but no
   machine-readable model list, and the A1 Q3 forbids invented names; `init` reports the configured
   list.
4. **Worker sessions.** Reuse ADR-022 `create_session` and wait for D41 for Claude creation, or add a
   new per-harness creation now? **Recommend reuse**; keep `create_session` free of prompt/model/agent;
   the first `send_prompt` carries them; Claude creation is a D41 follow-up.
5. **Discovery surface.** Add the lists to `get_harness_capabilities`, or a new global `list_models`?
   **Recommend the capabilities field** (no new tool, already session-scoped and live); add a
   `list_models` later only if a pre-session global view is needed.

## 12. Verification status

| Claim | Status | Basis |
| --- | --- | --- |
| OpenCode 1.19.4 accepts `model: {providerID, modelID}` and `agent` on `POST /session/:id/prompt_async` (204) and `POST /session/:id/message` | DOCUMENTED | 1.19.4 server docs; SDK `SessionPromptAsyncData`; `prompt.ts` |
| The 1.19.4 prompt resolves `input.model ?? agent.model ?? lastModel` and updates the session's agent/model | DOCUMENTED | 1.19.4 `prompt.ts` |
| `GET /config/providers` returns providers/default models; `GET /agent` returns agents | DOCUMENTED | 1.19.4 server docs |
| The installed OpenCode on `cirak.nevzatcirak.com` is 1.19.4 | DOCUMENTED (README pin); the host's live version OBSERVED in D42? | README/QUICKSTART; host OBSERVED for agents; the model/agent body not yet exercised |
| The current Bridge `send_prompt` has no model/agent and the manager fingerprints the prompt only | OBSERVED | repo code; D42 host |
| Claude Code `--model` accepts aliases or a full name; `--agent` exists; `--resume`/`--session-id` | DOCUMENTED | CLI reference, 2026-12-01 |
| The installed Claude 2.1.325 accepts a given alias/full name | UNVERIFIED | not probed; A1 Q3; S3 fake only |
| The current Claude two-user adapter carries one model and the fixed argv includes `--model` | OBSERVED | `argv.go`; `claudewire`; ADR-021 |
| Claude session creation is unavailable until D41/A1 | DOCUMENTED/UNVERIFIED | ADR-021 §6/§7; A1 §3; D41 |
| The live OpenCode model list, agent list and cost fields on the host | UNVERIFIED | S1/S2 against the live `/config/providers`/`/agent` |
| Cost/latency fields are present for a model only when the harness declares them | UNVERIFIED | provider metadata; no invented values |
| The `send_prompt` audit currently logs no prompt and will carry the effective model/agent | OBSERVED (current) / proposal | `internal/mcp/audit.go`; S2/S3 |
| The whole flow on a live host with both harnesses | UNVERIFIED | after D41; S1–S4 |

## References

- OpenCode 1.19.4 server docs, `/config/providers`, `/agent`, `/session/:id/message`,
  `/session/:id/prompt_async`: `https://github.com/anomalyco/opencode/blob/v1.19.4/packages/web/src/content/docs/server.mdx` (2026-12-01).
- OpenCode 1.19.4 SDK types: `https://github.com/anomalyco/opencode/blob/v1.19.4/packages/sdk/js/src/gen/types.gen.ts`.
- OpenCode 1.19.4 `packages/opencode/src/session/prompt.ts` (`PromptInput`, agent/model resolution).
- Claude Code CLI reference: `https://code.claude.com/docs/en/cli-reference` (2026-12-01).
- ADR-021 §6/§7/§8.5; ADR-021 A1 single-user (PROPOSED, PR #684); ADR-029 D40/D41; ADR-022;
  ADR-027; ADR-012; ADR-010; AGENTS.md.
- This repository: `internal/adapters/opencode/client.go`, `internal/execution/manager.go`,
  `internal/mcp/{tools,server,audit,discovery,claude,create}.go`,
  `internal/adapters/claudecode/argv.go`, `internal/claudewire/harness.go`,
  `internal/config/schema.go`; `README.md`; the D42 task.
