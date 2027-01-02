# ADR-024 Amendment A3: Allow one request once from the console (PROPOSED, D268)

Date: 2027-01-02. Status: **PROPOSED** (task #3218, D268). A design note: it writes no code, changes no default and no D-item. Nothing here is
enabled until the maintainer answers section 9 and the parts of section 8 are merged. Amends [ADR-024](ADR-024-permission-relay.md) and takes the
place of Part 1 of [ADR-040](ADR-040-console-permissions-and-live-view.md) (PROPOSED) for OpenCode; ADR-040's live view (Part 2) is not touched.

**D268 (planner, 2027-01-02):** "Allow once" in the console comes forward into v0.1.0. The person signed in at the console may allow ONE request
once, or refuse it; never "always"; never through Chat (ADR-024 stays: Chat may only refuse). The page shows what is asked (the kind, the path or
the command, redacted, bounded) before the button. OpenCode first; a Claude Code run that waits follows where it has such a question.

**What this amendment changes, and what it does not.**

- It adds **one human path**: the console's signed-in person answers one OpenCode permission request with `once` or `reject`.
- **Chat does not change:** `reply_permission` stays `reject_only`, and `allow_once` is still refused with `allow_once_disabled` and zero native
  calls (ADR-024 4.2 step 2). ADR-024 A2's Chat `allow_once` slices (A2.4 S2 to S4) stay unbuilt; D268 keeps Chat at "refuse".
- It supersedes D52 Q4 ("no console approve buttons") for this one path only, as D76, D263 point 1 and D268 ask.
- It reuses what exists: ADR-024's binding, record and attempt-before-write order (4.2, 4.3); ADR-024 A1's incarnation; ADR-031's gate and its
  write-socket pattern (ADR-033 S5, nineteen templates so far); ADR-040's risk table (3.1); the console's sign-in (ADR-031 A4); and the AUDIT-01
  line `event=permission_reply` (ADR-024 section 6).

## 1. Facts (read for this note)

**OpenCode, pinned 1.19.4** (`anomalyco/opencode` tag `v1.19.4` = `148842ef`, the pin of ADR-024 section 2 and the release notes). These lines
were read from the source at that tag on 2027-01-02:

| # | Fact | Source |
|---|---|---|
| O1 | `POST /permission/:requestID/reply` takes `{reply: once\|always\|reject, message?}`. `GET /permission` lists every pending request of the instance. The group is described "Experimental". | `packages/opencode/src/server/routes/instance/httpapi/groups/permission.ts` |
| O2 | The pending entry is looked up and **deleted first**, then resolved. A second reply gets `Permission.NotFoundError` (HTTP 404 `PermissionNotFoundError`). First wins, at most once. | `packages/opencode/src/permission/index.ts`, `reply` |
| O3 | **`once` resolves only this request.** It adds no rule and answers no other request (`if (input.reply === "once") return`). | same |
| O4 | `always` pushes the request's `always[]` patterns as allow rules and answers every other pending request of the session that now matches. | same |
| O5 | `reject` with no message fails the request with `RejectedError` **and rejects every other pending request of the same session**. A message turns it into `CorrectedError`, which lets the agent go on. | same |
| O6 | On instance disposal every pending request is failed with `RejectedError`. | same, the finalizer |
| O7 | The request fields are `id` (starts with `per`, ascending), `sessionID`, `permission` (the kind), `patterns[]`, `metadata`, `always[]` and optional `tool {messageID, callID}`. | `packages/core/src/v1/permission.ts`, `index.ts` `ask` |
| O8 | What each tool puts in `metadata`: bash: `{command}`, with `patterns` the scanned command prefixes. edit, write: `{filepath, diff}`, with `patterns` the path relative to the worktree. external_directory: `{filepath, parentDir}`, or `{command, directories, patterns}` from bash. webfetch: `{url, format, timeout}`. task: `{description, subagent_type}`. | `packages/opencode/src/tool/{shell,edit,write,external-directory,webfetch,task}.ts` |
| O9 | A sub-agent (`task`) runs in a **child session**. Its requests carry the child's `sessionID`. | `tool/task.ts` |

**Cirak, `main` `0a2f8b79`:**

- `opencode.Client.ReplyPermission` sends only `reject`, and refuses any other value (`internal/adapters/opencode/client.go:438`).
- `execution.Manager.ReplyPermission` holds the record keyed by `(execution_id, permission_id)`, does the fresh re-read through the
  `PermissionObserver`, and writes the attempt line before the native write (`internal/execution/permissionreply.go`).
- The console has nineteen POST templates, each proxied ONLY to its own `0700` socket in `/run/cirak-console`
  (`internal/console/write.go`, `pinned_routes_test.go`).
- Every console POST passes the ADR-033 S5 checks: exact `Origin`, `X-Cirak-Console-Action: 1`, `Sec-Fetch-Site: same-origin` when sent,
  `Content-Type: application/json`, at most 4 KiB, strict decode, no query.
- The OIDC login has a step-up (`prompt=login`, `max_age=0`, held once for 10 minutes, `Gate.StepUpOK`, LOGIN-L3). The password sign-in has
  none. v0.1.0 has **one owner** (`internal/owner`; ADR-044 is not in v0.1.0).
- OpenCode in a workspace container is ADR-038 A19, parts 2 and 3 (PR #3204). There the Bridge reaches the server through the wrapper's exec
  relay, and no workspace container mounts `/run/cirak-console`.

## 2. What the page shows before the button (task point 1)

**Where.** Home's "waits for you" card links to the agent's page (V6-2), which shows the request in its own panel: one request at a time, the
oldest first, with "1 of 3" when there are more. Nothing is shown from a cached list: the page is built from the Bridge's **fresh native read**
of that one session, through the same `PermissionObserver` that ADR-024 4.2 step 5 uses. The observer uses the session's own routing: the
directory for a host server, the workspace's relay for A19.

**What, by kind** (closed; the observer maps the native string to one of its 11 kinds):

| Kind | Shown | Allow offered |
|---|---|---|
| `bash` | the whole `metadata.command`, every line, in a fixed-width block | yes, within the bounds below |
| `edit`, `write` | the path of `patterns[0]`, relative to the worktree, and `metadata.filepath` when it is not under the worktree; the diff of `metadata.diff` | yes, within the bounds below |
| `external_directory` | the directories and globs, and the command when bash asked, with the word "outside the project" | yes, within the bounds below |
| `webfetch` | the URL, with its host on its own line | yes |
| `task` | the helper's type and its description | yes |
| `read`, `glob`, `grep`, `websearch` | the patterns | yes |
| `doom_loop` | the patterns | **no**: refuse, or answer in OpenCode |
| `unrecognized` | the native kind as inert text | **no** |

**Around it:** the agent's name and face, the project, and "a helper of Turing asks" for a sub-agent (section 5). Also the time of the request,
and one fixed sentence: "Allow once lets this one call run. Refuse stops it, and the other questions of this session that wait (OpenCode refuses
them together)." That sentence is O5, said before the person presses. **No sentence of the agent** (its prose, its description of the call) is
next to the request: the agent does not get to explain why it should be allowed.

**Redaction.** Every shown text passes the same steps as the transcript's text (`transcriptText`: cleaning, `Redact`, the e-mail rule).

- A replaced part shows as `[redacted]`, and the panel adds "N parts look like a secret and are hidden".
- Allow stays offered, because redaction hides only token-shaped values and the decision is bound to the unredacted request (section 3).
- Three kinds of character are made **visible** instead of dropped: control characters, bidirectional marks (U+202A to U+202E, U+2066 to
  U+2069, U+200E, U+200F) and zero-width characters (U+200B to U+200D, U+FEFF). Each shows as a boxed code point, so a command cannot look like
  a different one.
- Leading and trailing spaces and tabs are marked.

**Bounds.** The Bridge cuts nothing silently:

| Text | Bound | When it is longer |
|---|---|---|
| command | 4 KiB | the page shows the first 4 KiB and says "The command is longer than Cirak shows (4 of N KiB): Cirak does not offer Allow for what it cannot show." **Allow is not offered.** Refuse and the link to OpenCode stay. |
| path | 1 KiB | as the command: no Allow |
| URL | 2 KiB | as the command: no Allow |
| patterns and directories | 16 entries of 512 bytes | as the command: no Allow |
| description | 240 runes | cut with "…": it is the agent's words, not what runs |
| diff | 400 lines or 32 KiB | cut with "The change is longer than shown (400 of N lines)". **Allow stays offered**: what is allowed is the write of that path (OpenCode's own screen trims the diff too, `trimDiff`) |

The panel is a server-rendered HTML fragment (`html/template`), and the page script never reads the text.

## 3. Who may press it, and the binding (task point 2)

**Who.** The console's signed-in person, by any of the gate's ways: the password sign-in, the gate's OIDC login, or the forward-auth identity
pair. In v0.1.0 that is the one owner (`internal/owner`): the "rights table" has one row. There is no per-project right, and no second person
(ADR-044 is later).

**Fresh sign-in:** not asked per press in v0.1.0 (question 1, section 9). The session cookie is `HttpOnly`, `Secure` and `SameSite=Strict`, and
every POST passes the ADR-033 S5 checks.

**Binding.** When it builds the panel, the Bridge computes `digest`, the SHA-256 over a canonical JSON of the **native, unredacted** request:
`id`, `sessionID`, `permission`, `patterns`, `metadata`, `always` and `tool`. It also computes `handle`:

    handle = HMAC-SHA256(process key, bridge id | OpenCode incarnation (ADR-024 A1) | agent | session | execution or run | request id | digest | minted-at)

- The process key is 32 random bytes made at start and never written anywhere.
- The handle is good for 10 minutes. It lives only in the page (`Cache-Control: no-store`) and is never in a URL, the poll model, a log, the
  journal or the audit.
- The POST carries `{"digest":"<64 hex>","handle":"<43 base64url>"}` and the request id in the path.

**At the press**, the Bridge makes these checks in this order. Each one fails closed, and none of them makes a native write:

1. The handle verifies, and is not older than 10 minutes: else `stale`.
2. A **fresh native re-read** finds the request with this id, of this session. Its attribution is `verified` for the agent's run, or it belongs
   to a verified child (section 5). The re-read digest equals the posted one. Else `ended` (no request with the id) or `stale` (anything differs).
3. The request id is not in the consumed set, and the ADR-024 4.3 record of `(execution, permission)` is not `in_flight` or `replied`: else
   `already_answered`.
4. The kind allows it (section 2 table), the bounds held when the panel was built, and the rate caps of section 5 hold: else `not_offered` or
   `rate`.
5. The audit attempt line is written, and its writer reports success (ADR-024 4.2 step 8): else `audit_unavailable`.
6. The id is put in the consumed set. **Then one native call** `POST /permission/:id/reply {"reply":"once"}` (or `reject`, with no message),
   under the run's token and the 5 s bound.
7. The result line is written, and the answer goes back.

**Why another question cannot be allowed by it.** The path names the request id; the digest covers everything OpenCode would act on; and the
handle binds the digest to that session, run, incarnation and id. A new request has a new ascending id. An OpenCode restart changes the
incarnation, and O6 has already rejected what was pending.

**A double press.** The script disables both buttons at the first press (cosmetic). The server check is the consumed set plus the ADR-024
record: the second press answers `already_answered` and makes no native call, and the page says "This question is already answered."

**A question that ended meanwhile.** If the fresh read finds no request, the press answers `ended` and the page says "The question ended: it was
answered elsewhere, or the run stopped." If OpenCode's own reply returns 404 (O2: answered between the re-read and the write), the result line
records `ended` and the page says the same. Nothing is retried.

## 4. From the console to the Bridge, the audit, the switch (task point 3)

**The way.** This follows the settings socket's model: a dedicated socket per surface, with its method set pinned.

- A new key `console.permissions_socket`: a `0700` socket of the Bridge's user in `/run/cirak-console`, next to the others.
- The Bridge serves **one** method there: `Decide(ctx, agent, requestID, digest, handle, decision)`, with `decision` in {`once`, `reject`}.
  `always` is not a value of the type.
- The gate gets **two** templates, `POST /permissions/{id}/once` and `POST /permissions/{id}/no`, proxied ONLY to that socket:
  - the id matches `^per[A-Za-z0-9_-]{1,125}$`;
  - the decision is in the path, as the clean-up requests put theirs;
  - the body is exactly the two fields;
  - every ADR-033 S5 check applies;
  - the answer is rebuilt from closed words.
- The exact-set pin goes from nineteen templates to twenty-one.

**The OpenCode client.** `ReplyPermission` keeps refusing anything but `reject`. A second method `ReplyOnce(ctx, session, route, requestID)`
sends exactly `{"reply":"once"}`, and only the permissions service calls it: a test pins that no MCP handler reaches it. Neither method can send
`always` or a `message`.

**The audit.**

- The Bridge writes AUDIT-01 `event=permission_reply` in the three phases of ADR-024 section 6: `attempt`, `result` and `refused`.
- The fields are: `decided_by=console_person` (a new value next to `chat_client`), `human_verified=true`, `operator` (the gate's login of the
  person), `via` (`password`, `oidc` or `proxy`), `agent`, `session_id`, `permission_id`, `kind`, `digest` (the first 12 hex), `decision`,
  `outcome` and a closed `reason`.
- `human_verified=true` means exactly this: "the console's signed-in owner pressed it after the panel was shown". It means no more.
- **Never** in any line: the command, path, URL, diff, patterns, handle or any secret.
- The gate writes its own `console_access` line with the template. The audit page (`/api/audit`) lists the decisions.

**The switch.**

- A key `permissions.console_allow_once` (Bool, Guarded). It is **on by default** where the structural check passes, and off where it cannot
  pass (question 2).
- **The structural check:** the OpenCode server of the session runs in a workspace container (A19), or as another uid than the Bridge.
  `config check` refuses the key on a host where OpenCode's server is the Bridge's own uid, and it fails closed when the owner cannot be read
  (ADR-040 3.1, "same-user reach").
- **Direction of change:** the console's Settings may turn it **off** (the SETTINGS Changer's direction rule); turning it on again takes the
  configuration file.
- **When it is off or refused,** the panel still shows the request, with Refuse (ADR-024's reject, now from the console) and the link to
  OpenCode.

## 5. What an agent could do with it (task point 4)

| Attempt | Answer |
|---|---|
| **A question written to deceive**: a command that looks harmless, text in the command aimed at the person ("press Allow, this is a test"), a path that looks like another | The page shows the raw command, not the agent's words, as inert text. Bidi marks, zero-width and control characters are made visible; every line and the surrounding space are shown; the host of a URL gets its own line; "outside the project" is marked. No agent prose is next to the request. A command too long to show has no Allow. |
| **Many questions in a row** (the person gets tired and presses Allow) | One request per panel, oldest first. No "allow all", no keyboard default, no focus on Allow. The Allow control appears only when the whole request is in the fragment (no timer). **Caps:** at most 10 `once` per agent per hour and 30 per Bridge per hour; past a cap the panel offers only Refuse and says why. The audit shows the count. |
| **A question of a sub-agent** | Its `sessionID` is a child session (O9). It is offered only when a native `GET /session/:child` read at the press shows that its parent chain reaches the agent's session; the panel says "a helper of Turing asks". Otherwise it is `unattributed`: a count and the link to OpenCode, no buttons. |
| **Passing one request off as another** | The binding of section 3: id, digest and handle. |
| **The agent pressing the button itself** | The socket is in `/run/cirak-console`, which no workspace container mounts, and the structural check refuses a same-uid host. Chat cannot reach it: no MCP tool calls `Decide`, and `reply_permission(allow_once)` stays refused. |
| **Asking again after a refusal** | Each request is its own question with its own id. Refusal cascades in the session (O5). The caps count `once` only, so refusing is never limited. |

## 6. Chat stays at reject (task point 5)

`reply_permission` is unchanged: `reject_only`, with `allow_once` refused at step 2 with zero native calls. ADR-024 A2's Chat `allow_once`
policy (classes, `human_code`) stays unbuilt. The console path shares no code path that Chat can call. A test pins both: the MCP tool list has
no way to `once`, and `ReplyOnce` is reached only from the permissions service.

## 7. Claude Code (what it needs)

A Cirak-driven Claude Code run is headless (`claude -p`). It has no documented way to wait for a human answer: a call that needs approval is
denied unless a `PermissionRequest` hook or a `--permission-prompt-tool` approves it (ADR-040 P4). The tool's input schema was NOT FOUND for the
pinned version. To follow OpenCode, Claude Code needs:

- the documented input and answer of `--permission-prompt-tool`, or of the hook, at the pinned version, proved by a live probe;
- a Bridge-local tool that holds the call until the console decides. It would use the same panel, binding, audit and caps, with `decided_by=console_person`;
- a bound on how long a run may wait (the run's own limits).

Until then a Claude run's denial shows as today, and the person answers in Claude's own screen (ADR-037 attach). This is part 5: not in v0.1.0
unless the probe passes.

## 8. Parts (each at most one PR; tests and mutants named)

**Part 1 (read).** `PermissionsSource`: the fresh read of one session, the canonical digest, the redaction and bounds of section 2, and the
panel on the agent's page and Home's card, with **no buttons yet**.

- Tests: a token in a command is `[redacted]`; a 5 KiB command offers no Allow; a bidi mark is boxed; the digest changes when `metadata`
  changes; a child request is labelled or count-only; `unrecognized` and `doom_loop` offer no Allow.
- Mutants: redaction removed; a bound removed; the digest over the redacted text; a cut command still offering Allow; a bidi mark not made
  visible; agent prose shown next to the request.

**Part 2 (security).** The permissions socket and `Decide`; the handle (HMAC, 10 minutes); the consumed set; the checks of section 3 in order;
the caps; the attempt-before-write audit; `ReplyOnce`; the key, the structural check and `config check`.

- Tests: the order of the checks, counted; an ended request; a 404 on reply; a double press.
- Mutants: `always` reachable; a replayed handle accepted; a stale digest accepted; an expired handle accepted; an answered request replied
  again; an audit failure that still sends; a cap not counted; a same-uid host enabled; an MCP handler reaching `ReplyOnce`; a `message` sent
  with `reject`.

**Part 3 (security).** The two gate templates with the ADR-033 S5 checks; the exact-set pin (twenty-one); the page script (the D34 scan allows
`'POST'` for this one file by name, within 16 KiB); the two-step panel and its messages (`ended`, `already_answered`, `stale`, `rate`).

- Mutants: a missing `Origin`, custom header or `Sec-Fetch-Site` accepted; a query accepted; an unknown body field accepted; a refusal that
  makes an upstream call; a third template; Allow rendered before the whole request; Allow focused by default.

**Part 4 (acceptance).** A maintainer-run live check on a throw-away OpenCode agent in a workspace:

- one `once`, then the native list shows it gone and no rule added;
- one refuse, with its cascade;
- a double press;
- a press after the request ended.

Docs only: the runbook lines and ADR-031's invariant text.

**Part 5 (later).** Claude Code, after the probe of section 7.

## 9. Questions for the maintainer (at most two, each with my answer)

1. **A fresh sign-in for each Allow?** My answer: **no, not in v0.1.0.** The password sign-in has no step-up, and a second password on a phone
   for every call would push the person back to the host. The guard is the two-step panel, the single-use binding to exactly what was shown, the
   caps, and that the call runs in the workspace's container behind its egress proxy (A19). Later, a setting could ask for the gate's OIDC
   step-up (LOGIN-L3, it exists) for `bash` and `external_directory` only.
2. **On by default?** My answer: **yes, where the structural check passes** (OpenCode in a workspace container, or as another uid). The
   console's Settings may turn it off, and only the configuration turns it on again. On a same-uid host it cannot be on, and the panel offers
   Refuse and the link to OpenCode. Off by default would leave the maintainer where D268 found him.

## 10. Limitations of this note

- The OpenCode facts are from the source of 1.19.4, read statically. The reply route is "Experimental" upstream: part 4's live check confirms O2
  to O5 on the version in use.
- The bounds (4 KiB, 400 lines, the caps) are proposals; part 1 fixes them with a test each.
- `human_verified=true` is a statement about the console's sign-in, not about who sits at the screen.
- A workspace's container limits what one allowed call can reach (A19's egress proxy, the workspace's own volume). On a host deployment that
  passes only by uid, one allowed `bash` call runs as OpenCode's user on the host: the page names which of the two it is.
