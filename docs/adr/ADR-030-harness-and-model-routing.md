# ADR-030: harness and model routing for Chat (D42, ACCEPTED D44)

Date: 2026-12-01. Status: **ACCEPTED (D44, 2026-12-01)**. Maintainer decision **D44** (#117 comment
7320027715) accepted this ADR as recommended; the five questions of section 11 are decided there, and the
recommendations, slices and bounds below are unchanged. Maintainer direction **D42** (2026-12-01): “Chat,
workerları belirleyip hangisi için hangi modeli kullanacağını belirleyip bu 2 harness'ı kullanarak işleri
yaptıracak.” The maintainer chooses the worker (session), the harness and the model for the task, and
Cirak executes through its existing tools. This document writes no code; it proposes the contract and
the slices.

Binding inputs: ADR-010 (single writer), ADR-011/017/018/020 (execution, liveness, admin), ADR-012
and ADR-029 A1 (ACL and root admission), ADR-021 (Claude Code, two-user) and its A1 single-user mode
(**ACCEPTED D44**, #684), ADR-029 D40 (per-user Cirak) and D41 (single-user Claude Code chosen),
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
| OpenCode **1.19.4** server docs: `https://github.com/anomalyco/opencode/blob/v1.19.4/packages/web/src/content/docs/server.mdx` (accessed 2026-12-01) | `GET /config`, `GET /config/providers`, `GET /agent`, `POST /session/:id/prompt_async` body `{messageID?, model?, agent?, noReply?, system?, tools?, parts}` and `POST /session/:id/message` with the same body; `prompt_async` 204, `message` 200 |
| OpenCode **1.19.4** SDK types: `https://github.com/anomalyco/opencode/blob/v1.19.4/packages/sdk/js/src/gen/types.gen.ts` | `SessionPromptAsyncData`/`SessionPromptData`: `model?: {providerID, modelID}`, `agent?: string`; `Provider` (`key?`, `options`, `env`); `Agent` (`mode`, `permission`, `tools`; no `hidden`); `Model.cost` |
| OpenCode **1.19.4** `packages/opencode/src/session/prompt.ts` | `PromptInput`; `model = input.model ?? ag.model ?? currentModel(sessionID)`; `agent = agentName ? agents.get(agentName) : agents.defaultInfo()`; `currentModel` reads the session's stored model, then the last user message's model, then `provider.defaultModel()`; the agent is not sticky when omitted; explicit `model` bypasses `ag.model`; an unknown agent errors before the user message; an unknown model fails later in the run loop; `sessions.setAgentModel` runs when the pair differs |
| OpenCode **1.19.4** `packages/opencode/src/server/routes/instance/httpapi/handlers/session.ts` | `prompt_async`: `requireSession`, `promptSvc.prompt(...)` forked in the background, failures caught and published as `Session.Event.Error`, `HttpApiSchema.NoContent` (204); only a missing session fails synchronously |
| OpenCode **1.19.4** `.../handlers/config.ts`, `packages/opencode/src/agent/agent.ts` | `/config/providers` returns `{providers, default}` and can carry `Provider.key?`/`options` (credential-bearing); `/config` carries the global `model` (DOCUMENTED); `default_agent` in its response is **UNVERIFIED** (the SDK type does not establish it; S1 step 0 records it and the first visible primary is the fallback); `/agent` returns the SDK `Agent` shape (no `hidden`; the internal info has `hidden`) |
| Claude Code CLI reference: `https://code.claude.com/docs/en/cli-reference` (accessed 2026-12-01); model-config page | `--model` aliases (`sonnet`, `opus`, `haiku`, `fable`, `default`, `best`, `opusplan`, `sonnet[1m]`, `opus[1m]`) or full name; `--model` overrides the model a resumed session was saved on; aliases float; `--fallback-model`; `--resume`; `--session-id`; `--agent`; `--tools`; `--safe-mode`; a mistyped model is not rejected up front and fails on the first request |
| `README.md:47`, `docs/QUICKSTART.md` | the installed OpenCode is **1.19.4** (pinned) |
| `internal/adapters/opencode/client.go:169-227,259-263,298-315` | the typed decode/status-only error path, the current prompt body (`prompt_async`, `messageID`+`parts`), `/agent`, `/doc` |
| `internal/execution/manager.go:21-28,279-330,337-342,498-555` | the `Runner.Prompt` shape, the memory idempotency fingerprint (prompt only), key reservation, 204 then `running` |
| `internal/execution/reconcile.go:218-481`; ADR-020 | observer terminal proof, `MONITOR_EXPIRED`/`unknown`, the guard held on unknown, and the operator-only `release_guard` |
| `internal/mcp/tools.go:32-36`, `internal/mcp/server.go:409-411,426-455`, `internal/mcp/audit.go:18-22,137-208` | `PromptInput`, `send_prompt`, the audit line (prompt never logged) |
| `internal/mcp/discovery.go:31-42,433-447`, `internal/mcp/claude.go:196-207` | the current capabilities (`/agent`, `/doc`; Claude static) and the `Hidden` filter |
| `internal/dashboard/audit.go:37-49` | the dashboard audit ring's closed attribute allowlist; `model`/`agent` must be added there |
| `internal/config/schema.go:73,77-83` | `harness.opencode.*`, `harness.claude.*` |
| `internal/mcp/create.go:104-111`, `internal/lifecycle` | `create_session` (OpenCode, lifecycle roots, no model/agent/prompt) |
| `internal/adapters/claudecode/argv.go:33-34,160-190`, `internal/adapters/claudecode/runner/executor.go:67-72`, `internal/claudewire/harness.go:29,107,183` | the Claude `--model` pattern/argv, the runner `Request`, and the single-model harness |

## 1. Decision summary and recommendations

| # | Question | Recommendation |
| --- | --- | --- |
| 1 | Per-prompt selection | Optional `model` and `agent` on `send_prompt`; OpenCode receives `model: {providerID, modelID}` and `agent` in the existing `POST /session/{id}/prompt_async` body (1.19.4); Claude Code receives `--model` on its resumed `-p` run. The model/agent are resolved to an **effective** pair (the default when omitted) and **live-validated** against `/config/providers` and `/agent` before the idempotency key is reserved and before `Prompt`; `prompt_async` returns 204 and reports a later `session.error`, so the live validation is the reliable refusal. The idempotency fingerprint covers session, prompt, effective model and effective agent. The agent is OpenCode-only; the Claude `--agent` exists but is out of scope here (the D42 requirement names `--model` for Claude). |
| 2 | Allowlist and default | `harness.opencode.models`: exact `provider/model` entries, first = default. `harness.opencode.agents`: exact visible **primary** agent names, first = default. `harness.claude.models`: exact alias/full-name entries, first = default. A model/agent not in the relevant list is refused with a structured error before any native call; a listed-but-not-live pair is refused with `MODEL_UNAVAILABLE`/`AGENT_UNAVAILABLE`; no free-form string reaches the harness. `cirak init` writes only the **current default** OpenCode model and agent (from `GET /config`), shows the detected inventory and each agent's permission summary, and writes more entries only after an explicit operator choice; the Claude list is operator-supplied (the CLI documents no model list to enumerate). |
| 3 | Discovery tool | Add the allowed models/agents (objects with the allowed agent's permission summary), defaults and live OpenCode cost **only when the installed server declares it** to `get_harness_capabilities`; no new `list_models` tool. The capabilities read is already session-scoped and already makes the live `/agent` and `/doc` reads; it gains `/config` and `/config/providers`, with a credential-safe decode. A global `list_models` is the considered alternative. |
| 4 | Worker sessions | Reuse ADR-022 `create_session` for OpenCode (lifecycle roots, no prompt/model/agent in the create); the first `send_prompt` carries the model/agent. Claude Code session creation is **out of scope until D41's single-user mode lands**; today only existing Claude sessions are usable. |
| 5 | Audit | Every `send_prompt` audit line records the **effective** model and agent (the model only for Claude); the prompt text, history, tokens and raw idempotency key are never logged. The dashboard ring's closed `auditAttrs` list is amended for `model`/`agent`. The other mutating tools have no model/agent to record. |
| 6 | Slices | Four, section 8: S1 config/detection/capabilities; S2 OpenCode per-prompt; S3 Claude per-prompt; S4 worker-session flow and contracts. Each is RED-first with a fake OpenCode server asserting the request body and a fake Claude CLI asserting the argv; the named mutants are mandatory. S2 includes the 204-then-`session.error` path and the unknown/guard outcome. |

The D42 invariants are fixed: **no orchestrator runtime**, **Chat stays the supervisor**, **no background
loop**, **existing-session continuation stays the core**. Cirak adds two selection fields to an existing
tool and the lists that bound them; it does not choose workers or schedule work.

**D42 coverage.** This ADR's sections map to the decision as follows; no D42 item is left to an implicit
default.

| D42 requirement | Section |
| --- | --- |
| Chat chooses the worker/session | §5 (existing-session continuation; `create_session` is the optional fresh-worker path) |
| Chat chooses the harness (OpenCode or Claude Code) | §1, §2.1/§2.2, §5 (existing sessions; Claude creation waits for D41) |
| Chat chooses the model per task | §2, §3, §4, §6 (per-prompt model/agent, allowlist, capabilities, audit) |
| No orchestrator runtime, no background loop, no automatic replay | §1, §5, §7, §9 |
| Existing-session continuation stays the core | §5 |
| Native permissions and least privilege | §3.2, §7, §11 Q1 (default-only `init`, permission summary, listed-agent privilege delta) |

## 2. Per-prompt selection

### 2.1 OpenCode (installed 1.19.4)

The installed server accepts a per-prompt model and agent on both the synchronous and asynchronous
message routes:

- `POST /session/:id/prompt_async` (the route the Bridge already uses) with body
  `{messageID?, model?, agent?, noReply?, system?, tools?, parts}`; `model` is
  `{providerID, modelID}` and `agent` is the agent name (DOCUMENTED, OpenCode 1.19.4 server docs and
  the `SessionPromptAsyncData` type). `POST /session/:id/message` carries the same body (DOCUMENTED).
- **`prompt_async` has no application-level 4xx.** At 1.19.4 the handler calls `requireSession`, forks
  `promptSvc.prompt(...)` in the background (`Effect.forkIn(scope, { startImmediately: true })`), catches
  failures and publishes a `Session.Event.Error`, and returns `HttpApiSchema.NoContent` (204)
  immediately; only the missing-session lookup fails synchronously. An unknown **agent** publishes
  `Agent not found: "<name>"` before the user message exists; an unknown **model** is not validated in
  `createUserMessage`, is stored, and fails later in the run loop with `Model not found:
  <provider>/<model>` as a session error. The synchronous `POST /message` maps errors to 400, but the
  Bridge does not use it (§9).
- The server resolves `model = input.model ?? ag.model ?? currentModel(sessionID)` and
  `agent = agentName ? agents.get(agentName) : agents.defaultInfo()`; `currentModel` reads the
  session's stored model, then the last user message's model, then `provider.defaultModel()`. The agent
  is **not sticky** when omitted (only the model is); `defaultInfo()` is `cfg.default_agent` or the
  first non-subagent, non-hidden agent. An explicit `model` **bypasses `ag.model`**; the Bridge
  therefore always sends both values.
- The Bridge's current `Prompt` sends only `messageID` and `parts`
  (`internal/adapters/opencode/client.go:259-263`). The change is additive to that exact body; the
  `messageID` correlation and the 204 response handling are unchanged.

**Effective selection.** `send_prompt` resolves the model/agent as follows, in this order: the request's
`model`/`agent` if present; otherwise the first entry of the configured list. The Bridge **always sends
the effective model and agent** on the prompt (even when they equal the defaults), so a session whose
stored model is outside the allowlist cannot be used to escape the list; the agent is not sticky, so
sending it explicitly also pins the default. The session's selection may still be updated by the native
server; the next Bridge prompt re-sends the effective pair. The reason to send the agent explicitly is
that the server's `defaultInfo()` may be outside the allowlist, **not** that the agent is sticky (it is
not). An existing caller that omits both gets the configured defaults; a caller that omits only the
model gets
the list default, not the agent's own `ag.model` (that is the change for an agent configured with a
cheaper model).

**Pre-submission live validation.** After the list-membership checks and **before** the manager reserves
the idempotency key and before `Prompt`, `send_prompt` reads the session directory's live
`GET /config/providers` and `GET /agent` through the existing directory-scoped client. The read is
short-TTL cached (10 s per session directory; invalidated by a successful prompt that changes the pair)
and confirms that the effective model ID exists under its provider and that the effective agent exists
and is a visible primary. A missing model/agent is refused with `MODEL_UNAVAILABLE` /
`AGENT_UNAVAILABLE`; a failed validation read is refused with the same structured error naming the
failed read. In both cases nothing is submitted: no native `Prompt`, no key reservation, no user
message. This validation is the control that prevents the common stale-config failure; the 204 path
below is the residual race.

**The 204 path and the guard.** If a listed model/agent disappears between validation and the native
call, `prompt_async` still returns 204. The manager marks the execution `running` (`manager.go`
`work`); the native server publishes `session.error` before a user message (unknown agent) or later in
the run loop (unknown model). The observer (`reconcile.go`) looks for a correlated terminal assistant;
with no terminal proof it stays `running` only until the **first observe tick**; that probe finds the native
status absent or idle without terminal proof and `unresolved` sets `unknown` with `OBSERVATION_UNAVAILABLE` (the
session guard is still held). The later monitor deadline replaces the reason with `MONITOR_EXPIRED`. A correlated terminal
assistant error promotes the run to `failed` and releases the guard; a later correlated terminal proof
does the same. For the unknown-model case the native user message (and `setAgentModel`) has already
stored the bad pair before the run-loop failure, so the session's native selection now points at it;
after the guard is released, the next Bridge prompt re-sends the configured effective pair. Otherwise
only the ADR-020 operator-only
`release_guard` (or a restart) clears the guard. The operator runbook must say this; S2 tests both the
no-message/`session.error` path
(`running`, then `unknown`/`OBSERVATION_UNAVAILABLE` at the first tick, then `MONITOR_EXPIRED` at the monitor
deadline; guard held, no replay) and the terminal-assistant-error path (`failed`, guard released).

**Agent scope.** The `agent` selects the native primary agent for that session. The `harness.opencode.agents`
allowlist is restricted to visible **primary** agents (`mode` `primary` or `all`, not hidden); a
subagent (`mode: subagent`) is not selectable as the session's agent because it is the native agent's
delegation target, not a prompt entry point. The `get_harness_capabilities` report already separates
`primary_agents` and `subagents`; the new allowlist uses the same split and returns each allowed
agent's permission summary. The SDK `Agent` type of 1.19.4 has `mode`, `builtIn`, `model?`,
`permission` and `tools` and no `hidden`; the internal info has `hidden`, the repository's `Agent` struct has `Hidden` and capabilities
filters it (`internal/mcp/discovery.go:433-447`), and the three built-in utility agents (`compaction`,
`title`, `summary`) are primary and hidden. S1 step 0 records the live `/agent` shape and the S1
fixtures include those three; if the live shape does not carry `hidden`, the visible-primary rule must
exclude them by the recorded names (UNVERIFIED until S1 records it).

### 2.2 Claude Code

- The CLI accepts `--model <alias|full name>` (`sonnet`, `opus`, `haiku`, `fable`, `default`, `best`,
  `opusplan`, `sonnet[1m]`, `opus[1m]`, or a full model name) for the current session (DOCUMENTED, Claude Code CLI
  reference and model-config page, 2026-12-01). The model-config page says, verbatim, **"To resume on a model you
  choose, pass `--model` or set `ANTHROPIC_MODEL`"**; an explicit `--model` therefore overrides the saved model.
  Aliases **float** ("Aliases point to the recommended version for your provider and update over time"). The Bridge already passes `--model c.Model` in the fixed argv
  (`internal/adapters/claudecode/argv.go:160-164`) and validates the name with
  `modelPattern = ^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`; the pattern **rejects the bracketed `[1m]`
  aliases**, so v1 lists neither `sonnet[1m]` nor `opus[1m]`. If the operator needs them, the pattern
  must be widened and the S3 CLI test extended; they are not silently accepted.
- The per-prompt model is passed to the Claude runner for the one resumed `-p` run; the current
  `claudewire.Harness`/`runner.Config` carries a single `Model` and the `Executor` uses it
  (`internal/claudewire/harness.go:29,107,183`; `internal/adapters/claudecode/runner/executor.go:67-72`).
  The slice adds an optional per-run `Model` to `runner.Request` (or an equivalent prompt request),
  threads it through `Executor`/`BuildArgv`, and changes no other argv value. The **allowlist is
  enforced at that lowest choke point too**, not only in the MCP handler, so a future caller cannot
  bypass it; S3's "unlisted model reaches the CLI" mutant is tested there.
- **`--fallback-model` is never passed.** It would route around the allowlist; `CheckArgv` pins the
  exact argv and the S3 test asserts the flag is absent. A full model name is recommended over a
  floating alias for cost control; the alias is accepted only because the operator chose the exact
  string.
- A wrong **Claude** model is **not rejected up front**: the CLI starts and the first request produces
  an error. The documented failure is a session/result error, not an exit code on startup. The Bridge
  therefore maps a correlated terminal error to `failed`; if the child ends without terminal proof,
  the existing outcome is `unknown` (the ADR-021/ADR-011 rules), not a fabricated refusal. S3 uses a
  fake CLI that starts and then reports the error and asserts the execution outcome and guard.
- In two-user mode the argv is passed through a root-owned wrapper and a sudoers rule that allows only
  the pinned flags (ADR-021 §8.1). Whether that wrapper permits a varying per-run `--model` is
  **UNVERIFIED**; S3 must either extend the wrapper's pinned argument rule or keep `harness.claude.model`
  as the single two-user model and make per-prompt Claude model selection an A1/single-user feature.
- The Claude **agent** is **not** part of this ADR. The CLI has `--agent` (DOCUMENTED), but the D42
  requirement names only `--model` for Claude and the single-user Claude security design (ADR-021 A1)
  does not define an agent allowlist. A `send_prompt` with `agent` for a `claudecode:` session is
  refused (`AGENT_NOT_ALLOWED`/`INVALID_INPUT`); it never reaches the CLI.
- The model names accepted by the installed CLI version are **UNVERIFIED** (the A1's Q3; the CLI
  reference documents aliases, but the pinned 2.1.325's exact accepted set was not probed). The
  allowlist is operator-supplied exact strings; the `init` does not invent names.

### 2.3 Idempotency and replay

The execution manager keys a submission by `session + "\x00" + idempotency_key` and fingerprints only
the prompt today (`internal/execution/manager.go:279-330`). The fingerprint becomes a **length-prefixed**
encoding, not a NUL-delimited concatenation (the prompt may contain NUL):
`sha256(len(prompt)||prompt||len(effectiveModel)||effectiveModel||len(effectiveAgent)||effectiveAgent)`
(the Claude agent is empty). The key stays the caller's opaque value. Consequences:

- the same key + same session + same prompt + same effective model/agent returns the recorded execution
  (no new native call);
- the same key with a different model/agent is `IDEMPOTENCY_CONFLICT` and submits nothing;
- the model/agent resolution and **live validation** happen before the key is reserved
  (`manager.go:337-342`), so a refused or unavailable model/agent never reserves the key or writes a
  native message.

**Interface and execution view.** `Runner.Prompt(ctx, string, string, string)` is implemented by
`opencode.Client` and many test fakes; the slice should not widen that four-string method. It introduces
a request struct (for example `execution.PromptRequest{Session, Prompt, MessageID, Model, Agent}`) or a
small optional interface used by the manager, updates the OpenCode client and the fakes, and changes no
other `Runner` method. The effective `model` and `agent` are stored on the execution record as additive
fields and returned by `get_execution_status`/`get_execution_result`, so Chat can see what actually ran.
The audit line uses the same effective values.

## 3. Allowlist and default

### 3.1 Configuration

| Key | Env | Meaning |
| --- | --- | --- |
| `harness.opencode.models` | `CIRAK_OPENCODE_MODELS` | exact `provider/model` strings; first = default; at least one when the OpenCode adapter is enabled |
| `harness.opencode.agents` | `CIRAK_OPENCODE_AGENTS` | exact visible primary agent names; first = default; at least one when the OpenCode adapter is enabled |
| `harness.claude.models` | `CIRAK_CLAUDE_MODELS` | exact Claude Code alias/full-name strings; first = default; at least one when the Claude adapter is enabled |
| `harness.claude.model` (existing, ADR-021/027) | `CIRAK_CLAUDE_MODEL` | the existing single model: in two-user mode it must appear in `harness.claude.models`; in the A1 single-user mode (ACCEPTED D44) it is optional and, when present, must appear in the list. The first list entry is the default when it is absent or when `send_prompt` omits the model. |
| `harness.opencode.agent_permissions` (optional) | `CIRAK_OPENCODE_AGENT_PERMISSIONS` | advisory JSON map `agent -> {"edit":"…","bash":"…"}` written by `init` from the live `/agent` `permission` field; used only for the offline `config check` warning, never as authority (a project config can redefine the agent). |

All are `Guarded` like their neighbours. The new env names use the `CIRAK_` prefix so they are not
confused with OpenCode's own `OPENCODE_*` server variables. The `config check`:

- validates each list entry's syntax (OpenCode: split at the first `/`, non-empty provider and model —
  the model ID may contain further `/`; no whitespace/control; Claude: the existing `modelPattern`) and
  rejects duplicates; the same 128-byte provider/model and 64-byte agent bounds the `send_prompt`
  schema uses apply here too (A #727 P3-4);
- requires a non-empty list for an enabled adapter; an empty list is a refusal, not “no restriction”;
- requires `harness.claude.model`, when set, to be one of the Claude entries;
- cannot verify that an OpenCode model/agent exists on the live server (the check is offline); the
  `init` detection and the pre-submission live validation cover that (below);
- refuses a model/agent whose syntax or list membership the `send_prompt` path would reject; it cannot
  prove the live pair exists (that is the pre-submission validation's job), so a stale live pair is
  refused as `MODEL_UNAVAILABLE`/`AGENT_UNAVAILABLE`, never accepted and then silently run;
- warns when an allowlisted OpenCode agent's **recorded** permission summary says `edit` or `bash` is
  not `ask`/`deny`. The summary comes from the optional `harness.opencode.agent_permissions` map
  (`CIRAK_OPENCODE_AGENT_PERMISSIONS`, JSON `agent -> {"edit": "...", "bash": "..."}`) that `init`
  writes from the live `/agent` `permission` field. It is advisory, not authority: a project config can
  redefine an agent, and the live `get_harness_capabilities`/`init` read is authoritative. When the map
  is absent, `config check` says the warning is unavailable rather than guessing. `init` records only
  entries whose live `edit`/`bash` are `ask`/`deny`, so its own `config check` stays clean; a permissive
  agent is shown in the `init` summary and in the live capabilities read, and the warning covers a
  hand-edited map (C #726 P3-5).

A `send_prompt` model/agent not in the list is refused before any native call with a structured error
(`MODEL_NOT_ALLOWED` / `AGENT_NOT_ALLOWED`, additive to the existing `execution.Error` code set); a
listed pair that the live server no longer exposes is refused with `MODEL_UNAVAILABLE` /
`AGENT_UNAVAILABLE`. The native `prompt_async` route has no application-level 4xx (§2.1), so this
validation, not a native status, is the refusal. The audit line records the code and the syntax-valid
attempted value (bounded),
never the prompt. No free-form model or agent string reaches OpenCode or Claude.

**Input bounds.** The generated `send_prompt` schema gives `model` a maximum of 128 bytes and `agent` a
maximum of 64 bytes, with the allowlist's character set (OpenCode `provider/model`: a provider part and one or
more model parts of `[A-Za-z0-9][A-Za-z0-9._:@+-]*`; `@`/`+` are accepted so Vertex-style IDs are not
unrepresentable; agent names `[A-Za-z0-9][A-Za-z0-9._-]{0,63}`; Claude: the existing `modelPattern`). The handler
checks the syntax and the list before any live read or native call; a refused value is audited only when
it passes the syntax check, and the attempted value is truncated at the same bound. The same bound
applies to the live reads and the audit line, so a hostile multi-megabyte string cannot reach the
server, a log or the dashboard.

### 3.2 `cirak init` detection (OpenCode)

After the existing OpenCode selection/authentication, `init` may read, read-only:

- `GET /config` — the server's global `model` (`provider/model`, DOCUMENTED) and `default_agent`
  (**UNVERIFIED**: the OpenCode 1.19.4 server docs do not establish the field; S1 step 0 records it, and
  the first visible primary agent is the fallback). This is the source of the **global** model default;
  the `default` map of `/config/providers` is a **per-provider** map, not the global default. `/config`
  can also carry provider configuration, so the same allowlist decode applies: read only
  `model`/`default_agent` when present, never a provider `options`/`key`/`env` value.
- `GET /config/providers` — `{providers: Provider[], default: {[key: string]: string}}` (DOCUMENTED).
  This response is **credential-bearing**: the `Provider` type has `key?`, `options` (whose config form
  can carry `apiKey`/`baseURL`) and `env`. `init` decodes only `id`, `name`, model IDs, the
  per-provider `default` and declared `cost`; it never puts provider `options`, `key` or `env` into a
  log, an audit line, the config, the summary or capabilities. The existing client already returns a
  status-only error for a non-2xx and caps a response at 8 MiB (`client.go:210-222`); the new decode
  must keep that shape.
- `GET /agent` — the same inventory `get_harness_capabilities` uses, plus each agent's `permission`
  summary for the warning above (DOCUMENTED). The SDK `Agent` type has `mode`, `permission` and `tools`
  and no `hidden`; the internal info has `hidden`, and the repository's existing filter uses it
  (`internal/mcp/discovery.go:433-447`). The three built-in utility agents are primary and hidden; S1
  records the live shape.

The summary gains one line per harness, for example:

```
opencode    default provider/a (global model), default agent build; detected 2 models, 2 agents
            build edit=allow bash=allow; plan edit=deny bash=deny
claude      2 models configured (sonnet default, opus)
```

The common case asks **no new question**, but `init` writes only the **current default model and
agent**: the global `model` from `GET /config` (DOCUMENTED) and the `default_agent` when the live response
establishes it (**UNVERIFIED**; when absent, the first visible primary agent). It writes no other list entry by
default. The detected inventory and each
agent's `permission` summary are shown, not written. Widening the lists requires an explicit operator
choice — an explicit flag (for example `--all-detected`) or editing the file — and the choice displays
the permission summary and, when declared, the model cost; a plain `init` never grants the MCP caller a
new agent or a new expensive model silently. If `GET /config` has no global model, `init` writes no
model list and tells the operator to supply one; it does not guess the first provider/model. If the
global model or default agent is absent from the live inventory (a provider not yet authenticated, a
custom provider not loaded, or a default that is hidden/subagent), the default-only path writes no
list for that value and says so in the summary; only an explicit `--allow-model`/`--allow-agent`
entry that names an absent value refuses (C #726 P2-1, P3-2). `--all-detected` is refused together
with `--yes`: the all-or-nothing widening needs the summary on screen, and the per-entry flags are the
non-interactive form (A #727 P3-2a). The detection re-reads the listener owner immediately before each
credential-bearing read, so a listener that changes hands cannot receive it (A #727 P3-1).

If the live server is unreachable or `/config`, `/config/providers` or `/agent` is not available,
`init` reports the affected values as UNVERIFIED and writes no new list (the existing config is kept);
the `config check` then refuses a missing list only when the adapter is enabled, with a message that
names the flag/URL to fix. The existing-config replacement question (R2-5) runs first, as it does
today. The `agent_permissions` map is written from the same `/agent` read and is advisory only.

The **Claude** list is not detected: the CLI does not document a machine-readable model list and the
A1's Q3 forbids inventing names. `init` reports the configured list, or `none configured`; the operator
supplies the exact strings. A `--claude`-style explicit flag is not needed for the list; it is the A1's
enabling gate for the mode, not this ADR.

### 3.3 Defaults and cost/latency

For `send_prompt`, the first list entry is the default for both harnesses; the Bridge sends it
explicitly. For `init`, the default written first is the **global** `model` from `GET /config`
(DOCUMENTED) and `default_agent` when established (**UNVERIFIED**; otherwise the first visible primary);
the `default` map of `/config/providers` is a per-provider map and is not treated as the global default. Cost and latency are **never invented or
converted**: OpenCode model metadata may carry `cost` and `limit`, but the units are not stated in the
documentation read; the fields are labelled "as declared by the server, unit not stated" and are never
converted or compared across providers. They are exposed only when the installed response carries them;
Claude Code declares no such data, so none is reported. The audit and the capabilities evidence label
the source (`live /config`, `live /config/providers`, `configuration`).

## 4. Discovery surface

**Recommendation: extend `get_harness_capabilities`; do not add a second discovery tool in this ADR.**

- The tool is already session-scoped and already performs the live `/agent` and `/doc` reads
  (`internal/mcp/discovery.go:31-42,433-447`); it gains the live `/config` and `/config/providers`
  reads for the global default and the OpenCode models, and the `/agent` read now carries each
  allowed agent's `permission` summary.
- New fields: `allowed_models`, `allowed_agents` (objects with `name`, `mode` and a `permission`
  summary for `edit`/`bash`, not just strings), `default_model`, `default_agent`, and an optional
  `models` list with `id`/`provider`/`default`/`cost` **only when the server declares cost**. The
  existing `PrimaryAgents`/`Subagents` stay; the Claude block gains `models`/`default_model` from the
  configured list and no cost/latency.
- `allowed_agents` carry `permission_source` (`live`, `recorded` or `unavailable`) so the advisory map can
  never be mistaken for the live definition (A #727 P3-2c). An empty reduction is `unavailable`, never an
  omitted field.
- The `permission` summary is a **conservative privilege ceiling**: for each of `edit` and `bash` it is the
  least restrictive action over every rule whose permission name wildcard-matches the tool (`*`, an exact
  name or a `prefix*` form), across all patterns. OpenCode evaluates its patterns and last-match order, so
  the summary can overstate the effective privilege; it is not the effective permission (C #734 P3-2).
  The reducer is depth- and size-bounded; an over-large, deeply nested or unknown value is `unavailable`.
  A documented-shape value nested deeper than four levels is deliberately `unavailable` rather than reduced.
- The `/agent` `permission` field is decoded tolerantly: the SDK object whose `bash` is a record, the
  `PermissionV1.Ruleset` array and the flat string object are all accepted; an unknown shape yields an
  empty summary and never fails the agent list or the existing discovery decode. A record's summary is
  the least restrictive action (`allow` > `ask` > `deny`), because the summary must expose the
  privilege delta (C #726 P1-1).
- `cost` is projected to the documented numeric `input`, `output`, `cache.read` and `cache.write`
  fields and re-encoded; any other or malformed value is not declared and never fails the provider
  list. The live model list is capped at 500 entries and the evidence says so, so a large catalogue is
  not relayed unbounded (C #726 P3-3).
- The `evidence` string names the live/config source; a `/config`, `/config/providers` or `/agent`
  failure makes the affected fields `unknown` (the rest of the capabilities still answer), never a
  fabricated list. `allowed_agents` is the configured list; the live `/agent` definition is included
  as evidence, not as authority.
- The live `/config/providers` decode is the credential-safe allowlist of §3.2: no provider `key`,
  `options` or `env` reaches the output, an audit line, a log or a page. The response is capped at
  8 MiB like the existing client.
- The live reads are directory-scoped and are made for the session's own instance; a project
  `opencode.json`/`.opencode/agents/*.md` can redefine a built-in name, its `mode`/`model`/`prompt`/
  `permission`, and can add a custom provider with `options.baseURL` (project config overrides
  global). The capabilities show the live definition summary rather than claiming the name pins it.
  `send_prompt` refuses `AGENT_UNAVAILABLE` when the live agent is no longer a visible primary; it
  does not silently use a name whose definition changed.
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
  2. `get_harness_capabilities` for the chosen session — allowed models/agents, each allowed agent's
     permission summary, defaults and live evidence;
  3. `send_prompt` with the task, the selected model and (OpenCode) the selected agent; the Bridge
     checks the list, the live pair and the bounds before the key or the native call;
  4. read `get_execution_status`/`get_execution_result` — the effective model/agent are on the
     execution view — then continue the same session for follow-ups.
- A **Claude Code session cannot be created** today: ADR-021 has no creation path, the A1 single-user
  mode (ACCEPTED D44, D41) lists `--session-id` as out of scope, and the existing Claude sessions are the
  only usable ones (`claudecode:` IDs from the operator list/root admission once A1 lands). The ADR
  records this dependency explicitly. A future per-harness creation can add a `harness` field and a
  Claude path; it is not part of this proposal.
- The Bridge never runs an orchestration loop, never queues more than one message per session (held as the person's text until the agent finishes: ADR-043, D173, MSG-1; it is sent as an ordinary prompt by the Bridge's one loop that waits for a verdict, never as a second prompt behind a running one), and never chooses the
  worker or the model on its own. The Chat is the supervisor; the existing-session continuation and the
  one-shot `send_prompt` remain the core; `create_session` is the optional fresh-worker entry it already
  is. The contracts and the quickstart carry this flow (`docs/CONTRACTS.md`, create and send sections;
  `docs/QUICKSTART.md` section 6).

## 6. Audit

`send_prompt` already writes exactly one audit line per call outcome and never logs the prompt, history,
tokens, headers or the raw idempotency key (`internal/mcp/audit.go:19-22,137-208`). The line gains:

- `model` — the **effective** model (OpenCode `provider/model`, Claude the exact model string);
- `agent` — the effective OpenCode agent (omitted for Claude; OpenCode always sends the effective
  agent);
- the existing `harness`/`session_id`/`execution_id`/`idem` tag/`outcome`/`principal`/`admitted_by`.

Rationale: the effective values are the ones that actually ran; the request may have omitted them and
used the defaults. A refused `send_prompt` (unlisted or unavailable model/agent) records the
syntax-valid, bounded attempted value and the error code; the prompt is never in the line, and a
provider key/`options` value is never read into it. The other mutating tools have no model/agent to
record: `interrupt_execution`, `reply_permission`, `create_session`, the archive tools, and the
permission reply are unchanged. A replay logs the same effective values and `outcome=replay`.

The dashboard ring drops every attribute not in its closed `auditAttrs` list
(`internal/dashboard/audit.go:37-49`); S2 adds `model` and `agent` there, otherwise the new fields are
invisible on `/audit` and `/api/audit` even though they are in the journal. The values stay
length-bounded and are never free text from the prompt. The execution view gains the same additive
`model`/`agent` fields (`Execution` JSON) so `get_execution_status`/`get_execution_result` show what
ran.

## 7. Security and invariants

- **The allowlist is the authority for selection, not the model's or agent's own claims.** A
  prompt-injected session can ask for any string, but only a configured model/agent reaches the
  harness. The agent can change the native tool/permission set, so an unlisted agent is refused even
  though the server might accept it; the OpenCode agent list is restricted to visible primaries, and
  the native subagents remain the primary agent's delegation, not a per-prompt choice.
- **The listed-agent privilege delta is explicit.** `build` and `plan` (and a custom agent) can differ
  in their native `permission`/`tools`; the MCP caller — Chat, which reads repository content and can
  be prompt-injected — chooses among the **listed** agents on every prompt. That is why `init` writes
  only the current default agent, widening needs an explicit operator choice showing the permission
  summary, `get_harness_capabilities` returns each allowed agent's `permission` summary, and
  `config check` warns when the recorded summary has `edit`/`bash` not `ask`/`deny`. Native permission
  prompts still apply and Cirak never approves them, which bounds but does not remove the delta; Q1
  states this consequence.
- **The effective pair is sent explicitly and live-validated.** A session's stored model (OpenCode
  updates it on each prompt) cannot leave the allowlist through `send_prompt`; the next prompt
  re-applies the configured/requested pair. The live `/config/providers` + `/agent` validation runs
  before the key is reserved and before `Prompt`; a listed-but-not-live model/agent is
  `MODEL_UNAVAILABLE`/`AGENT_UNAVAILABLE`. The residual race is the 204-then-`session.error` path in
  §2.1, whose `unknown`/guard outcome is documented and tested.
- **No authority from a model or agent.** The model/agent never widens the ACL, the roots, the writer
  lock, the native permission prompts or the Claude tool profile. The OpenCode agent's own native
  configuration still applies and Cirak never approves a native permission prompt; the Claude adapter
  keeps `--tools Read,Glob,Grep`, `--disallowedTools mcp__*`, `--permission-mode default`,
  `--permission-prompts none`, never passes `--fallback-model` and keeps the A1's single-user controls
  (when D41 lands).
- **The allowlist authorises names, not native definitions.** A project `opencode.json` or
  `.opencode/agents/*.md` can redefine a built-in `build`/`plan` (mode, model, prompt, permission), and
  a custom `provider` can set `options.baseURL`; project config overrides global. A listed name does not
  pin the endpoint or the tool set. The live capabilities/`init` read shows the definition summary;
  `send_prompt` refuses `AGENT_UNAVAILABLE` if the live agent is no longer a visible primary. This is
  pre-existing trust in the repository's project config, not a new Cirak claim; the ADR states the
  limit instead of promising the name is the definition.
- **No secrets and no prompt in audit.** The model/agent are the only new audit fields; the prompt,
  transcript, token, provider key and raw key stay out. `/config/providers` is a read-only GET but its
  response is **credential-bearing** (`Provider.key?`, `options`, `env`); the Bridge decodes only the
  allowlist of §3.2 (`id`, `name`, model IDs, per-provider default, declared `cost`), never stores,
  logs or echoes `key`/`options`/`env`, returns only the HTTP status for a non-2xx, and caps the
  response at 8 MiB. A fake provider with decoy credentials asserts none appears in any output, log,
  audit line or capabilities field. "The Bridge never reads provider credentials" was false at the
  HTTP level and is removed.
- **Cost is an operator decision.** The allowlist bounds which models can be used; the audit records
  the effective model; cost hints are shown only when the harness declares them, with the unit
  "declared by the server, not stated" and no conversion or cross-provider comparison. A prompt
  injection cannot select an unlisted expensive model.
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
  `/config`, `/config/providers` + `/agent` reads; the **default-only** write, the detected inventory
  shown but not written, and the explicit widening path with each agent's permission summary and
  declared cost; the `get_harness_capabilities` fields (allowed/default/live/permission summary/cost
  only if declared); the Claude configured list; the `harness.claude.model` relationship; the
  credential-safe decode. RED/GREEN: the lists parse and refuse duplicates/empty/invalid; a non-listed
  entry is refused; the default is the global `/config.model` (DOCUMENTED) and `default_agent` when established
  (**UNVERIFIED**, S1 step 0) — not a per-provider `default` entry; the init summary golden shows inventory + permission summary but writes only the
  default; a widening without the explicit flag writes nothing extra; a missing `/config`,
  `/config/providers` or `/agent` is UNVERIFIED, not a failure; the capabilities include the live
  agents/models, each allowed agent's permission summary and no invented/converted cost; a decoy
  provider `key`/`options.apiKey` appears in no output, log, audit line or capabilities field; the
  fixture includes `compaction`/`title`/`summary` hidden agents; `config check` warns on a recorded
  `edit`/`bash` that is not `ask`/`deny`. Mutants: free-form/unlisted accepted; default not first;
  hidden agent included; cost invented or converted; config accepted but unlisted; init writes the full
  inventory; init writes a fabricated list; the full `Provider` is decoded (decoy key leaks); the
  permission summary is omitted.
- **S2 — OpenCode per-prompt selection.** `PromptInput.model/agent` with the bounds; the request
  struct/optional interface instead of a widened four-string `Runner.Prompt`; the manager and
  `opencode.Client.Prompt` body; the allowlist/default/effective; the **pre-submission live validation**
  (`/config/providers` + `/agent`, short TTL); the idempotency fingerprint; the audit line; the
  execution view. RED/GREEN: the fake body equals the expected body; an unlisted model/agent is refused
  before any prompt; a listed-but-not-live model/agent is `MODEL_UNAVAILABLE`/`AGENT_UNAVAILABLE` with
  **zero** `Prompt` calls and no key reservation; a failed validation read submits nothing; the default
  is sent explicitly; the same key with a different model is `IDEMPOTENCY_CONFLICT`; the fingerprint is
  length-prefixed and a prompt containing NUL cannot collide with a different pair; the effective values
  are audited, are on the execution view, and the prompt is not; the dashboard ring shows `model`/
  `agent` after `auditAttrs` is amended; a decoy provider key never appears; the 204-then-`session.error`
  / no-user-message fake yields `running`, then `unknown`/`OBSERVATION_UNAVAILABLE` at the first tick and
  `MONITOR_EXPIRED` at the deadline, with the guard held and no replay, while a correlated terminal assistant error
  yields `failed` and releases the guard.
  Mutants: skip the live validation; validate after the key is reserved; treat 204 as success; release
  the guard on `unknown`; accept a free-form model; an unlisted model reaches the harness; the
  fingerprint ignores the model or remains NUL-delimited; the default is not sent; the agent is not
  validated; the prompt appears in the audit; the full `Provider` is decoded.
- **S3 — Claude per-prompt model.** The `PromptInput.model` for `claudecode:`; the `agent` refused; the
  runner/`ArgvConfig`/`Executor` carries the per-run model; the `--model` argv value; the allowlist/
  default; the alias policy (`[1m]` out under the current `modelPattern`); `--fallback-model` never
  passed; the wrong-model outcome; the wrapper; the idempotency; the audit. RED/GREEN: the fake Claude
  argv has exactly `--model <entry>` and no `--fallback-model`; an unlisted model is refused at the
  executor/`BuildArgv` choke point as well as in MCP; the default is used when omitted; the Claude agent
  is refused; the same key with a different model conflicts; the audit has the model and no prompt; a
  fake CLI that starts and then reports a model error yields the documented `failed`/`unknown` outcome
  and guard; `sonnet[1m]` is refused by the pattern (or the widened pattern and test, if chosen); the
  two-user wrapper either permits the per-run value or the ADR keeps one two-user model. Mutants: an
  unlisted model reaches the CLI; the model is not in argv; `--fallback-model` is passed; the
  idempotency ignores it; the Claude agent is accepted; the audit logs the prompt; the wrapper is
  bypassed.
- **S4 — worker-session flow and contracts.** `create_session` stays OpenCode-only with no model/agent/
  prompt; the Chat flow (find/create → capabilities with permission summary → send with model/agent →
  result/history with effective pair) is the documented flow; the Claude-creation dependency on D41/A1
  is stated; the contracts/CONTRACTS, QUICKSTART and the ADR cross-links are updated. RED/GREEN:
  `create_session` rejects model/agent and a prompt; the new-session fake flow sends the selected
  model/agent on the first prompt; an existing session continues with a different model/agent; an agent
  switch is visible in the capabilities permission summary; a Claude creation is refused with a clear
  dependency message; the audit covers both; the flow cannot bypass the live validation or the
  capabilities. Mutants: `create_session` accepts a model; a Claude creation is accepted before D41; a
  new-session prompt ignores the selected model; the flow bypasses the capabilities or the validation.

Order: S1 → S2 and S3 (independent) → S4. No slice changes the two-user Claude mode, the OpenCode MCP
tool contract, the existing-session continuation, or the D40/A1 security controls.

## 9. Alternatives

- **Free-form model/agent.** Rejected: a prompt-injected session could select an unknown or expensive
  provider/model or an agent with a wider native tool set; the allowlist will be the only way.
- **Full live inventory as the allowlist.** Rejected: it bounds nothing and gives the MCP caller every
  detected agent, including a permissive custom one; `init` writes only the current default and widening
  is an explicit operator choice with the permission summary.
- **Rely on the native 4xx for a stale model/agent.** Rejected: `prompt_async` returns 204 and reports
  a later `session.error`; the live pre-submission validation is required.
- **Decode the whole `/config/providers` `Provider`.** Rejected: it can carry `key`/`options`; the
  allowlist decode of §3.2 is the rule.
- **`--fallback-model`.** Rejected: it would route around the allowlist; never passed.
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
  operator must maintain the lists when providers/models/agents change; `init` writes only the current
  default and the live validation keeps the failure visible. A listed agent can differ in native
  permissions; the MCP caller chooses among the listed ones, so the default-only `init`, the permission
  summary and the `config check` warning are part of the control, not documentation.
- The OpenCode model/agent availability is a live property; a listed model can disappear or a listed
  agent can be renamed between `init` and a prompt. The Bridge refuses before the key/Prompt when the
  live read says it is gone (`MODEL_UNAVAILABLE`/`AGENT_UNAVAILABLE`). If it disappears in the small
  race after validation, `prompt_async` still returns 204 and the native server publishes
  `session.error`; the run is `running` only until the first observe tick, then `unknown`/`OBSERVATION_UNAVAILABLE`,
  or `failed` if a correlated terminal assistant error arrives; the monitor deadline later replaces the reason with
  `MONITOR_EXPIRED`. The guard is held in the unknown case. The operator
  release is ADR-020's `release_guard`; the runbook says so. `get_harness_capabilities` is the truthful
  live view. The exact live list on the host is UNVERIFIED until S1/S2 run there.
- The Claude model aliases/full names accepted by the installed 2.1.325 are UNVERIFIED; aliases float,
  the operator list should use full names for cost control, `[1m]` is out under the current
  `modelPattern`, and `--fallback-model` is never passed. A wrong entry starts the CLI and fails on the
  first request; it is `failed` with a correlated terminal error or `unknown` without terminal proof,
  never a fabricated refusal, and it cannot widen the tool profile. Whether the two-user wrapper
  permits a varying `--model` is UNVERIFIED.
- The OpenCode session's **model** is intentionally overridden by the effective pair on each Bridge
  prompt; the **agent is not sticky** when omitted. An interactive human changing the session's model
  in the TUI is reset on the next Bridge prompt. That is the price of the allowlist; the audit shows
  the effective model and agent.
- The model/agent fields are additive to `send_prompt`, `get_harness_capabilities`, the execution view
  and the audit. An existing client that omits both gets the configured defaults sent explicitly; a
  client that omits only the model gets the list default, **not** the agent's own `ag.model` (a change
  for an agent configured with a cheaper model). There is no native write on a refused selection.
- The allowlist authorises **names**, not native definitions: a project `opencode.json`/agent markdown
  or a custom provider `options.baseURL` can change what a listed name means. The live capabilities
  show the definition summary; the ADR states this residual instead of claiming the name pins the
  endpoint or the tool set.
- **Native auxiliary agents run outside the selectable list.** `compaction`, `title` and `summary` are
  native primary (hidden) agents; their model is chosen by native configuration (`small_model` or the
  provider default), not by `send_prompt`, so session content can reach a model outside the list through
  that native mechanism. This is stated as a residual, not a Chat-selectable path (review #710 P3-4).
- **No extra prompt fields.** The Bridge never sends `tools`, `system` or `noReply`; `send_prompt`
  carries the prompt parts, the effective model and the effective agent only (review #710 P3-5).
- The 10 s live-validation cache means a model/agent that vanishes can still be accepted for up to 10 s;
  the 204 path of section 2.1 is the stated bound (review #710 P3-5).
- `/config/providers` is credential-bearing; the allowlist decode and the decoy-key tests bound the
  exposure, but a compromised OpenCode server remains outside Cirak's authority. Cost fields are
  labelled "as declared by the server, unit not stated" and are not converted or compared.
- Claude Code session creation remains unavailable until D41/A1 lands; the Chat uses existing Claude
  sessions. A worker that needs a new Claude session is a D41 follow-up, not a hidden capability of this
  ADR.

## 11. Decided (D44, 2026-12-01)

The maintainer accepted ADR-030 as recommended in D44 (#117 comment 7320027715). The five questions are
closed with these answers (verbatim in meaning; the recommendations and their rationale below are kept,
and no slice or bound changes):

1. **Agent allowlist.** The exact `harness.opencode.agents` list, detected by `init`; the default-only
   write and explicit widening of section 3.2 remain.
2. **Default model/agent.** The first configured entry is the default and is sent explicitly.
3. **Claude model list.** Operator-only.
4. **Worker sessions.** Reuse ADR-022 `create_session`; Claude Code creation after D41.
5. **Discovery surface.** The lists live in `get_harness_capabilities`; no new `list_models` tool.

The questions and recommendations as reviewed are kept below as the rationale; all five are answered as
recommended.

### Questions and recommendations (unchanged)

1. **Question 1 — Agent allowlist.** Require `harness.opencode.agents` (exact visible primary names, first default)
   and detect it at `init`, or accept any agent the live `/agent` returns? **Recommend the exact
   config list, with `init` writing only the current default and widening only by explicit choice**:
   it is stable, auditable and least-privilege. The consequence is stated: the MCP caller (Chat, which
   can be prompt-injected) chooses among the listed agents; listed agents can differ in native
   `permission`/`tools` (`build` vs `plan`); `get_harness_capabilities` returns each allowed agent's
   permission summary and `config check` warns on an `edit`/`bash` that is not `ask`/`deny`. Native
   subagents remain the primary agent's delegation.
2. **Question 2 — Default model/agent.** Use the first configured entry as the default and always send it, or defer
   to the OpenCode server's current/default model when the prompt omits one? **Recommend the first
   configured entry, sent explicitly** (the server's default may change outside the allowlist; `init`
   writes the **global** `/config.model` and `default_agent` when established (**UNVERIFIED**, S1 step 0) first,
   not a per-provider `default`; the audit is the effective value). An explicit model bypasses an agent's own `ag.model`; state that in
   the runbook.
3. **Question 3 — Claude model list.** Keep `harness.claude.models` operator-only exact strings, or have `init`
   attempt to enumerate the CLI? **Recommend operator-only**: the CLI documents aliases but no
   machine-readable model list, aliases float, and the A1 Q3 forbids invented names; `init` reports the
   configured list. Prefer full names; `[1m]` is out under the current pattern; `--fallback-model` is
   never passed.
4. **Question 4 — Worker sessions.** Reuse ADR-022 `create_session` and wait for D41 for Claude creation, or add a
   new per-harness creation now? **Recommend reuse**; keep `create_session` free of prompt/model/agent;
   the first `send_prompt` carries them and the live validation; Claude creation is a D41 follow-up.
5. **Question 5 — Discovery surface.** Add the lists to `get_harness_capabilities`, or a new global `list_models`?
   **Recommend the capabilities field** (no new tool, already session-scoped and live; it gains
   `/config`, `/config/providers`, the allowed-agent permission summary and the live definition
   evidence); add a `list_models` later only if a pre-session global view is needed.

### Carried to S1 (known corrections)

The eleven P3s from the accept reviews #709 (C) and #710 (A) are carried to ADR-030 S1. Three statements were
known inaccurate and are corrected in this revision; the rest are implementation/verification work for the slice:

- **C P3-a** — the 204-path intermediate state/reason code: corrected in section 2.1, section 10 and the
  verification table; the S2 expectation (first tick `OBSERVATION_UNAVAILABLE`, deadline `MONITOR_EXPIRED`) is
  carried to S2.
- **C P3-b** — `default_agent` on `GET /config`: marked **UNVERIFIED** in sections 0/3.2/12; S1 step 0 records it
  and uses the first visible primary fallback.
- **C P3-c** — live validation versus replay: carry to S2 (validate only a new submission, after the replay/pending
  branches, and add the replay test).
- **C P3-d** — the Claude executor's own prompt-only fingerprint: carry to S3.
- **C P3-e** — citation/quote hygiene: corrected the `handlers/agent.ts` path (now `agent/agent.ts`) and the
  `--model` sentence (verbatim model-config quote). The `/agent` projection rule and the remaining citation work
  are carried to S1.
- **C P3-f** — input charset: implement the chosen policy in S1; document whether `@`/`+` variants are out of v1.
- **A P3-1** — permission drift and per-entry widening: implement per-entry `--allow-agent`/`--allow-model` in S1;
  the live permission comparison is carried to S1/S2. **S2 disposition:** declined — the recorded map is
  advisory by §3.2/§7, and the live summary in `get_harness_capabilities` is the stated control; `send_prompt`
  refuses only when the live agent is no longer a visible primary.
- **A P3-2** — `/agent` projection and citations: implement the decode projection in S1 and finish the citations.
- **A P3-3** — replay ordering: same as C P3-c, carried to S2.
- **A P3-4** — auxiliary native agents (`compaction`, `title`, `summary`): state the residual in section 7 in S1.
- **A P3-5** — charset, `tools`/`system`/`noReply`, and the 10 s cache bound: carry the wording and bounds to S1.

No recommendation, bound or D44 answer changes.

## 12. Verification status

| Claim | Status | Basis |
| --- | --- | --- |
| OpenCode 1.19.4 accepts `model: {providerID, modelID}` and `agent` on `POST /session/:id/prompt_async` and `POST /session/:id/message`; `prompt_async` returns 204 and reports failures as a later `session.error`, while `message` maps errors to 400 | DOCUMENTED | 1.19.4 server docs; SDK `SessionPromptAsyncData`; `handlers/session.ts`; `prompt.ts` |
| The 1.19.4 prompt resolves `model = input.model ?? ag.model ?? currentModel(sessionID)` and `agent = agentName ? agents.get(agentName) : agents.defaultInfo()`; the agent is not sticky when omitted; explicit `model` bypasses `ag.model`; `currentModel` reads session model, last user model, then provider default | DOCUMENTED | 1.19.4 `prompt.ts` |
| `GET /config/providers` returns `{providers, default}` and can carry `Provider.key?`/`options`; `GET /config` carries the global `model` (DOCUMENTED), while `default_agent` in its response is **UNVERIFIED** (S1 step 0; first visible primary fallback); `GET /agent` returns the SDK `Agent` shape (no `hidden`; the internal info has `hidden`) | DOCUMENTED / default_agent UNVERIFIED | 1.19.4 server docs; SDK types; `handlers/config.ts`; `packages/opencode/src/agent/agent.ts` |
| The `default` map of `/config/providers` is per-provider; the global default is `/config.model` | DOCUMENTED | 1.19.4 server docs/SDK |
| The installed OpenCode on `cirak.nevzatcirak.com` is 1.19.4 | DOCUMENTED (README pin); host live version OBSERVED only for the agent list in D42 | README/QUICKSTART; the model/agent body is not yet exercised |
| The current Bridge `send_prompt` has no model/agent and the manager fingerprints the prompt only | OBSERVED | repo code; D42 host |
| A live `/config/providers` + `/agent` validation before `Prompt` is possible with the existing directory-scoped client | DOCUMENTED (the reads exist) / proposal | `client.go`; `discovery.go`; S2 |
| Claude Code `--model` accepts aliases (`sonnet`, `opus`, `haiku`, `fable`, `default`, `best`, `opusplan`, `sonnet[1m]`, `opus[1m]`) or a full name; it overrides a resumed model; aliases float; a mistyped value fails on the first request; `--fallback-model` exists; `--agent` exists; `--resume`/`--session-id` | DOCUMENTED | CLI reference and model-config page, 2026-12-01 |
| The installed Claude 2.1.325 accepts a given alias/full name, and the wrong-model end state | UNVERIFIED | not probed; A1 Q3; S3 fake only |
| The current Claude two-user adapter carries one model, the fixed argv includes `--model`, and the wrapper may pin it | OBSERVED / UNVERIFIED wrapper | `argv.go`; `claudewire`; ADR-021 §8.1; S3 |
| Claude session creation is unavailable until D41/A1 | DOCUMENTED/UNVERIFIED | ADR-021 §6/§7; A1 §3; D41 |
| The live OpenCode model list, agent list, hidden shape and cost fields on the host | UNVERIFIED | S1/S2 against the live `/config`, `/config/providers`/`/agent` |
| Cost/limit units are declared by the server with an unstated unit; no conversion/comparison | UNVERIFIED | provider metadata; label only |
| The `send_prompt` audit currently logs no prompt and will carry the effective model/agent; the dashboard ring needs `model`/`agent` added to `auditAttrs` | OBSERVED (current) / proposal | `internal/mcp/audit.go`; `internal/dashboard/audit.go`; S2/S3 |
| A 204 after a stale pair leaves the run `running` until the first observe tick, then `unknown`/`OBSERVATION_UNAVAILABLE` (the monitor deadline later says `MONITOR_EXPIRED`) with the guard held, unless a correlated terminal error promotes it to `failed` | OBSERVED in code / derived; live UNVERIFIED | `manager.go`; `reconcile.go`; ADR-020; S2 |
| The whole flow on a live host with both harnesses | UNVERIFIED | after D41; S1–S4 |

## References

- OpenCode 1.19.4 server docs, `/config`, `/config/providers`, `/agent`, `/session/:id/message`,
  `/session/:id/prompt_async`: `https://github.com/anomalyco/opencode/blob/v1.19.4/packages/web/src/content/docs/server.mdx` (2026-12-01).
- OpenCode 1.19.4 SDK types: `https://github.com/anomalyco/opencode/blob/v1.19.4/packages/sdk/js/src/gen/types.gen.ts`.
- OpenCode 1.19.4 `packages/opencode/src/session/prompt.ts` (`PromptInput`, resolution, errors) and
  `packages/opencode/src/server/routes/instance/httpapi/handlers/session.ts` (`prompt_async`),
  `handlers/config.ts`, `packages/opencode/src/agent/agent.ts`.
- Claude Code CLI reference: `https://code.claude.com/docs/en/cli-reference`; model configuration:
  `https://code.claude.com/docs/en/model-config` (2026-12-01).
- ADR-021 §6/§7/§8.1/§8.5; ADR-021 A1 single-user (ACCEPTED D44, #684); ADR-029 D40/D41; ADR-022;
  ADR-027; ADR-012; ADR-010; ADR-020; AGENTS.md.
- This repository: `internal/adapters/opencode/client.go`, `internal/execution/manager.go`,
  `internal/execution/reconcile.go`, `internal/mcp/{tools,server,audit,discovery,claude,create}.go`,
  `internal/dashboard/audit.go`, `internal/adapters/claudecode/argv.go`,
  `internal/adapters/claudecode/runner/executor.go`, `internal/claudewire/harness.go`,
  `internal/config/schema.go`; `README.md`; the D42 task.
