# ADR-024 Amendment A3: Allow one request once from the console (PROPOSED, D268, D269)

Date: 2027-01-02. Status: **PROPOSED** (tasks #3218, #3241 and #3265; D268, D269). A design note: it writes no code and changes no D-item. Nothing
here is enabled until the parts of section 8 are merged and the live check of part 4 has passed. Amends [ADR-024](ADR-024-permission-relay.md) and
takes the place of Part 1 of [ADR-040](ADR-040-console-permissions-and-live-view.md) (PROPOSED) for OpenCode; ADR-040's live view (Part 2) is
not touched. Third version: after A's first read (#3229, 2 P1, 4 P2, 5 P3), D269, and A's second read (#3256, 3 P2, 5 P3); section 11 gives
each finding the line that answers it.

**D268 (planner, 2027-01-02):** "Allow once" in the console comes forward into v0.1.0. The person signed in at the console may allow ONE request
once, or refuse it; never "always"; never through Chat (ADR-024 stays: Chat may only refuse). The page shows what is asked (the kind, the path or
the command, redacted, bounded) before the button. OpenCode first; a Claude Code run that waits follows where it has such a question.

**D269 (planner, 2027-01-02), after A's read:**
1. Attribution: `permission.incarnation: observed` is a precondition. Without it the page shows the question and Refuse by the way of #3228, and
   says what is missing. No second rule of trust.
2. **Off by default.** It goes on by the person's own yes after the live check (part 4) and after probe 2 (the agent cannot read the OpenCode
   server's password). Where probe 2 fails, the page says plainly that the container is the wall, not this button.
3. No Allow where any part of what is asked was cut or redacted, a diff included.
4. The steps of ADR-024 4.2 stay, all of them: read-only mode, the guard held by this run, the identity of the directory, the writer latch. One
   atomic claim.
5. Allow for a command, a write or a folder outside needs a sign-in of this session not older than 60 minutes; a forward-auth identity alone
   may only refuse.

**What this amendment changes, and what it does not.**

- It adds **one human path**: the console's signed-in person answers one OpenCode permission request with `once` or `reject`.
- **Chat does not change:** `reply_permission` stays `reject_only`, and `allow_once` is still refused with `allow_once_disabled` and zero native
  calls (ADR-024 4.2 step 2). ADR-024 A2's Chat `allow_once` slices (A2.4 S2 to S4) stay unbuilt; D268 keeps Chat at "refuse".
- It supersedes D52 Q4 ("no console approve buttons") for this one path only, as D76, D263 point 1 and D268 ask.
- It reuses what exists: ADR-024's binding, record and attempt-before-write order (4.2, 4.3), all of its steps; ADR-024 A1's incarnation (a
  precondition, D269.1); ADR-031's gate and its write-socket pattern (ADR-033 S5); ADR-040's risk table (3.1); the console's sign-in (ADR-031
  A4); the AUDIT-01 line `event=permission_reply` (ADR-024 section 6); and the stop that refuses a run's pending questions (ADR-024 A1.6, #3228).
- It adds **no second rule of trust**: a request is answered from the console only when ADR-024's own attribution says `verified` (D269.1).

## 1. Facts (read for this note)

**OpenCode, pinned 1.19.4** (`anomalyco/opencode` tag `v1.19.4` = `148842ef`, the pin of ADR-024 section 2 and the release notes). These lines
were read from the source at that tag on 2027-01-02; part 4 runs them live before the switch may be turned on:

| # | Fact | Source |
|---|---|---|
| O1 | `POST /permission/:requestID/reply` takes `{reply: once\|always\|reject, message?}`. `GET /permission` lists every pending request of the instance. The group is described "Experimental". The route is guarded only by the server's own password: **whoever can read that password can answer a request without Cirak** (section 5). | `packages/opencode/src/server/routes/instance/httpapi/groups/permission.ts` |
| O2 | The pending entry is looked up and **deleted first**, then resolved. A second reply gets `Permission.NotFoundError` (HTTP 404 `PermissionNotFoundError`). First wins, at most once. | `packages/opencode/src/permission/index.ts`, `reply` |
| O3 | **`once` resolves only this request.** It adds no rule and answers no other request (`if (input.reply === "once") return`). | same |
| O4 | `always` pushes the request's `always[]` patterns as allow rules and answers every other pending request of the session that now matches. | same |
| O5 | `reject` with no message fails the request with `RejectedError` **and rejects every other pending request of the same session**. A message turns it into `CorrectedError`, which lets the agent go on. | same |
| O6 | On instance disposal every pending request is failed with `RejectedError`. | same, the finalizer |
| O7 | The request fields are `id` (starts with `per`, ascending), `sessionID`, `permission` (the kind), `patterns[]`, `metadata`, `always[]` and optional `tool {messageID, callID}`. | `packages/core/src/v1/permission.ts`, `index.ts` `ask` |
| O8 | What each tool puts in `metadata`: bash: `{command}`, with `patterns` the scanned command prefixes. edit, write: `{filepath, diff}`, with `patterns` the path relative to the worktree. external_directory: `{filepath, parentDir}`, or `{command, directories, patterns}` from bash. webfetch: `{url, format, timeout}`. task: `{description, subagent_type}`. | `packages/opencode/src/tool/{shell,edit,write,external-directory,webfetch,task}.ts` |
| O9 | A sub-agent (`task`) runs in a **child session**. Its requests carry the child's `sessionID`. | `tool/task.ts` |
| O10 | `GET /global/health` answers the server's `version` (a semantic version). The server gives no time of its start. | `server/routes/instance/httpapi/groups/global.ts` |

**Cirak, `main` `f6e65a5d` (the counts and lines below checked again on `55a8bbad`):**

- `opencode.Client.ReplyPermission` sends only `reject`, and refuses any other value (`internal/adapters/opencode/client.go`).
- `execution.Manager.ReplyPermission` holds the record keyed by `(execution_id, permission_id)`, does the fresh re-read through the
  `PermissionObserver`, and writes the attempt line before the native write (`internal/execution/permissionreply.go`).
- `permission.incarnation` defaults to `off` (`internal/config/schema.go`). Then the observer answers `unattributed/identity_unverified` for
  every request (ADR-024 A1.1), `pending_permission` carries no id, and `reply_permission` is refused `not_verified`: what #3217 found live.
- A stop refuses the pending requests of the run's own session before it aborts, audited (`policy_rule=stop_rejects_pending`, ADR-024 A1.6,
  #3228). That way does not need attribution.
- The console's writes are each proxied ONLY to their own `0700` socket in `/run/cirak-console` (`internal/console/write.go`). The exact set is
  the list `pinnedWrites` of `internal/console/pinned_routes_test.go`: 41 entries today. The pin test is that list, not a number.
- Every console POST passes the ADR-033 S5 checks: exact `Origin`, `X-Cirak-Console-Action: 1`, `Sec-Fetch-Site: same-origin` when sent,
  `Content-Type: application/json`, at most 4 KiB, strict decode, no query.
- The sign-in cookies differ. The password session's cookie is `SameSite=Strict` and the session records when it was made (`made`; idle 30
  minutes, 12 hours at most: `internal/console/passlogin.go`). The gate's OIDC session cookie is `SameSite=Lax` (`internal/console/oidc.go`,
  which says why), and that session records only when it expires (`oidcSession.expires`), not when the person signed in.
- No console template stops a run today: the gate's stop is a workspace's (`/workspaces/{id}/stop`). A run's stop is `Manager.Interrupt`,
  reached from Chat's `interrupt_execution`. An execution id is 32 lower-case hex (`execution.token`).
- The console signs in by password, by the gate's OIDC login, or by the forward-auth identity pair of a trusted proxy. The OIDC login has a
  step-up (`prompt=login`, `max_age=0`, held once for 10 minutes, `Gate.StepUpOK`, LOGIN-L3). v0.1.0 has **one owner** (`internal/owner`;
  ADR-044 is not in v0.1.0).
- OpenCode in a workspace container is ADR-038 A19, parts 2 and 3 (#3204). There the Bridge reaches the server through the wrapper's exec relay,
  and no workspace container mounts `/run/cirak-console`. A19's **probe 2** (can the agent's user read the OpenCode server's password, and does
  the reply route refuse without it) needs an account key and has **not** been run (#3201 stage 10).

## 2. What the page shows before the button

**Where.** Home's "waits for you" card links to the agent's page (V6-2), which shows the request in its own panel: one request at a time, the
oldest first, with "1 of 3" when there are more. Nothing is shown from a cached list: the page is built from the Bridge's **fresh native read**
of that one session, through the same `PermissionObserver` that ADR-024 4.2 step 5 uses, with the session's own routing (the directory for a
host server, the workspace's relay for A19).

**When attribution is off** (`permission.incarnation` is not `observed`, D269.1): the panel shows the count and the kind of what waits, and
says: "Cirak cannot tell which run asked this (permission.incarnation is off), so it offers no Allow here. Refuse stops the run and refuses its
questions first." Its one button is **Stop and refuse**, which is the stop of ADR-024 A1.6 (#3228): it needs no attribution, and it refuses
only the questions of the run's own session. No other rule decides whose question it is. The way from the console to the Bridge for this button
is its own method and template (section 4, `StopRun`), built in parts 2 and 3; until they are merged the panel shows the question and the link to
OpenCode, and no button.

**What, by kind** (closed; the observer maps the native string to one of its 11 kinds):

| Kind | Shown | Allow offered |
|---|---|---|
| `bash` | the whole `metadata.command`, every line, in a fixed-width block | yes, only if nothing of it is cut or redacted |
| `edit`, `write` | the path of `patterns[0]`, relative to the worktree, and `metadata.filepath` when it is not under the worktree; the whole diff of `metadata.diff` | yes, only if nothing of the path or the diff is cut or redacted |
| `external_directory` | the directories and globs, and the command when bash asked, with the word "outside the project" | yes, only if nothing is cut or redacted |
| `webfetch` | the URL; its host on its own line, in Unicode and, when they differ, in punycode next to it | yes, only if nothing is cut or redacted |
| `task` | the helper's type; its task under the label "written by the agent" | yes, only if nothing is cut or redacted |
| `websearch` | the query text that leaves the machine | yes, when the native request carries the query (part 1 confirms the field); else **no** |
| `read`, `glob`, `grep` | the patterns | yes, only if nothing is cut or redacted |
| `doom_loop` | the patterns | **no**: refuse, or answer in OpenCode |
| `unrecognized` | the native kind as inert text | **no** |

**Around it:** the agent's name and face, the project, the time of the request, and one fixed sentence: "Allow once lets this one call run.
Refuse stops it, and the other questions of this session that wait (OpenCode refuses them together)." That sentence is O5, said before the
person presses. **No sentence of the agent argues for the request**: its prose and its explanations are not on the panel. The one text of the
agent that is shown is a `task`'s description, because it is what is asked (the helper's work), and it is labelled as the agent's words.

**Redaction.** Every shown text passes the same steps as the transcript's text (`transcriptText`: cleaning, `Redact`, the e-mail rule).

- A replaced part shows as `[redacted]`, and the panel says "N parts look like a secret and are hidden".
- **Then Allow is not offered** (D269.3). The person refuses, or answers in OpenCode's own screen, which shows the unredacted request. An agent
  that hides a command in a secret-shaped blob gets no Allow for it.
- Three kinds of character are made **visible** instead of dropped: control characters, bidirectional marks (U+202A to U+202E, U+2066 to
  U+2069, U+200E, U+200F) and zero-width characters (U+200B to U+200D, U+FEFF). Each shows as a boxed code point, so a command cannot look like
  a different one.
- Leading and trailing spaces and tabs are marked.
- A string of the request that is not valid UTF-8, or holds a lone surrogate (`\ud800` to `\udfff` unpaired), counts as **cut**: decoding would
  replace it with U+FFFD, so the text shown and the text OpenCode acts on would differ, and RFC 8785 is not defined for it. No Allow.

**Only what is shown, or known to be harmless** (a closed world). For each kind the panel has a closed list of the fields of the request it knows:
the top-level fields `id`, `sessionID`, `permission`, `patterns`, `metadata`, `always`, `tool`, and in `metadata` the keys of O8 for that kind.
Each known key is either **shown** (the table below) or named here as **harmless for one call**: `webfetch`'s `format` (text, markdown or html)
and `timeout` (shown as a number next to the URL), `external_directory`'s `parentDir` (shown with the directories), the `tool` reference
(`messageID`, `callID`) and `always` (the patterns "always" would add; `once` adds no rule, O3). **Any other key**, in `metadata` or at the top
level, is treated as a cut part: no Allow, and the panel says "This request carries a field Cirak does not show: Cirak does not offer Allow for
it." A field that a later OpenCode adds (a working directory, a flag of the command, an option of a fetch) is bound by the digest, but the person
never allows what nobody showed. A new key is added to the list only with a test and a line of this note.

**Bounds.** The Bridge cuts nothing silently, and **no Allow is offered for anything cut** (D269.3):

| Text | Bound | When it is longer |
|---|---|---|
| command | 4 KiB | the first 4 KiB, and "The command is longer than Cirak shows (4 of N KiB): Cirak does not offer Allow for what it cannot show." Refuse and the link to OpenCode stay. |
| path | 1 KiB | as the command |
| URL | 2 KiB | as the command |
| patterns and directories | 16 entries of 512 bytes | as the command |
| a `task`'s description | 2 KiB | as the command |
| diff | 400 lines or 32 KiB | the first 400 lines, and "The change is longer than shown (400 of N lines): Cirak does not offer Allow for a change it cannot show." What is allowed is the write of that **content**, so the part not shown counts. |

The panel is a server-rendered HTML fragment (`html/template`), and the page script never reads the text. The fragment carries its digest in the
same element as the text it was computed from; the page's live script replaces that element **as one node**, never the text or the digest alone,
so the digest of an old request never sits next to the text of a new one.

## 3. Who may press it, and the binding

**Who** (D269.5). The console's signed-in person; in v0.1.0 that is the one owner (`internal/owner`). There is no per-project right and no
second person (ADR-044 is later).

| Way the session was signed in | Refuse | Allow for `read`, `glob`, `grep`, `websearch`, `webfetch`, `task` | Allow for `bash`, `edit`, `write`, `external_directory` |
|---|---|---|---|
| password, or the gate's OIDC login | yes | yes | only when that sign-in is **not older than 60 minutes**; else the panel says "Sign in again to allow a command, a change or a folder outside" and links to the sign-in |
| forward-auth identity pair alone | yes | **no** | **no** |

The age is the time of the interactive sign-in of this session:

- a password session: its `made`, which it records already (section 1);
- an OIDC session: part 3 adds `made` (the time of the callback that made the session) to `oidcSession`, next to `expires`; a session made before
  that part has no `made` and counts as older than 60 minutes;
- **one way per request.** The way is the session cookie the request carries: a password or an OIDC cookie decides, whatever identity pair a proxy
  adds; the forward-auth row applies only to a request with no session cookie of the gate.

What protects the POST is the ADR-033 S5 checks (exact `Origin`, `X-Cirak-Console-Action: 1`, `Content-Type: application/json`,
`Sec-Fetch-Site` when sent), not the cookie: the password cookie is `SameSite=Strict`, the OIDC cookie `SameSite=Lax` (section 1). The OIDC
step-up (LOGIN-L3) stays the later, stricter option.

`webfetch` is in the middle column as D269.5 names it ("a command, a write or a folder outside"). A fetch can carry data out in its URL, as a
command can; the egress proxy is the only wall for it, and not every deployment has one. Whether `webfetch` moves to the last column is question 1
of section 9.

**Binding.** When it builds the panel, the Bridge computes `digest`, the SHA-256 over the **native, unredacted** request: `id`, `sessionID`,
`permission`, `patterns`, `metadata`, `always` and `tool`. The bytes hashed are the request's JSON in the canonical form of RFC 8785 (JCS:
sorted keys, the shortest number form, no escaping beyond what JSON needs, strings as received with no Unicode normalisation), so the same
request always gives the same digest. The POST carries `{"digest":"<64 hex>"}` and the request id in the path. There is no handle, no process
key and no consumed set: the single use is the ADR-024 4.3 record, and OpenCode's own first-wins (O2) is the second line.

**At the press**, the Bridge makes ADR-024 4.2's checks, **all of them, in this order** (D269.4). Each one fails closed, and none before step 9
makes a native write:

1. `BRIDGE_READ_ONLY=1` refuses it, reject included (4.2 step 1). `Decide` is in the Bridge's set of mutations, so it is refused there and
   audited as every mutation is.
2. Inputs: the id matches `^per[A-Za-z0-9_-]{1,125}$`, the digest is 64 hex, the decision is `once` or `reject`, no other field (4.2 step 2).
3. The agent's run exists in this writer, its session is authorized, its state is `waiting_for_permission`, and the session's guard is held **by
   this execution** (4.2 step 3). A run that ended or was stopped (ADR-024 A1.6) fails here: `ended`.
4. **One atomic claim:** the ADR-024 4.3 record of `(execution, permission)` goes to `in_flight` under the record's lock, here rather than at
   step 8. If it is already `in_flight`, `unknown` or `replied`: `already_answered`. Every later check that fails before step 9 sets it to
   `refused` (nothing was sent; 4.3 evaluates a `refused` record again on the next press). Two presses, in one tab or two, cannot both pass here.
5. **Fresh native re-read** (4.2 step 5): the request with this id exists, its `sessionID` is the run's session, and its attribution is
   `verified` (which needs `permission.incarnation: observed`). The re-read digest equals the posted one. Else `ended` (no request with the id),
   `not_verified`, or `stale` (anything differs).
6. The kind, the redaction and the bounds allow it (section 2, computed again from the re-read), the sign-in allows it (the table above), and the
   caps of section 5 hold: else `not_offered`, `sign_in_again` or `rate`.
7. **Directory identity recheck** (ADR-014, 4.2 step 7), immediately before the write.
8. The attempt line is written and its writer reports success (4.2 step 8). `Decide` shares the **writer latch** of 4.2: a journal that hangs
   latches it, and after a failed result write every later call, Chat's and the console's, is refused. Else `audit_unavailable`.
9. **Under the run's token**, the run's state and guard are checked again (as `ReplyPermission` does between 4.2's steps 3 and 9: the token is
   taken before that second check and held across the write); then **one native call** `POST /permission/:id/reply {"reply":"once"}` (or
   `reject`, with no message), under the 5 s bound.
10. The result line is written (4.2 step 9), the record becomes `replied`, and the answer goes back.

**Why another question cannot be allowed by it.** The path names the request id, and the digest covers everything OpenCode would act on. A new
request has a new ascending id. An OpenCode restart changes the incarnation, and O6 has already rejected what was pending.

**A double press.** The script disables both buttons at the first press (cosmetic). The server check is the claim of step 4: the second press
answers `already_answered`, makes no native call, and the page says "This question is already answered."

**A question that ended meanwhile.** If the fresh read finds no request, the press answers `ended` and the page says "The question ended: it was
answered elsewhere, or the run stopped." If OpenCode's reply returns 404 (O2: answered between the re-read and the write), the result line records
`ended` and the page says the same.

**An unknown outcome** (a timeout or a 5xx on the reply). The record becomes `unknown`, as 4.3 keeps it: the id is never claimed again, and the page says "Cirak does not know whether OpenCode took the answer: look in OpenCode." It never says "try again". Nothing is retried.

## 4. From the console to the Bridge, the audit, the switch

**The way.** This follows the settings socket's model: a dedicated socket per surface, with its method set pinned.

- A new key `console.permissions_socket`: a `0700` socket of the Bridge's user in `/run/cirak-console`, next to the others.
- The Bridge serves **two** methods there, and no other:
  - `Decide(ctx, agent, requestID, digest, decision)`, with `decision` in {`once`, `reject`}. `always` is not a value of the type.
  - `StopRun(ctx, executionID)`: the **Stop and refuse** of the attribution-off panel (section 2). It is `Manager.Interrupt`, so it refuses the
    pending questions of the run's own session first and audits them (`policy_rule=stop_rejects_pending`, ADR-024 A1.6), then aborts. Its checks,
    in order: `BRIDGE_READ_ONLY=1` refuses it (it is a mutation); the id matches `^[0-9a-f]{32}$` and the body is empty; the run exists in this
    writer, its session is authorized, it is not terminal, and the session's guard is held by this execution (else `ended`); the attempt line is
    written under the shared writer latch before anything native (else `audit_unavailable`); the stop; the result line. It needs no attribution
    and no digest, takes no cap, and is allowed to every way of sign-in (a refusal, D269.5). The answer is a closed word: `stopped`, `ended`,
    `read_only`, `audit_unavailable`, `unknown`.
- The gate gets **three** templates, proxied ONLY to that socket; each passes every ADR-033 S5 check, and its answer is rebuilt from closed words:
  - `POST /permissions/{id}/once` and `POST /permissions/{id}/no`: the id matches `^per[A-Za-z0-9_-]{1,125}$`; the decision is in the path,
    as the clean-up requests put theirs; the body is exactly the one field `digest`;
  - `POST /runs/{id}/stop`: the id matches `^[0-9a-f]{32}$`; the body is `{}`.
- The three templates are added to the list `pinnedWrites`; the pin test is the list.

**The OpenCode client.** `ReplyPermission` keeps refusing anything but `reject`. A second method `ReplyOnce(ctx, session, route, requestID)`
sends exactly `{"reply":"once"}`, and only the permissions service calls it: a test pins that no MCP handler reaches it. Neither method can send
`always` or a `message`.

**The audit.**

- The Bridge writes AUDIT-01 `event=permission_reply` in the three phases of ADR-024 section 6: `attempt`, `result` and `refused`. `StopRun`
  writes the lines the stop writes today (the interrupt and A1.6's refusals), with `decided_by=console_person` and the fields below.
- The fields are: `decided_by=console_person` (a new value next to `chat_client`), `human_verified=true`, `operator` (the gate's login of the
  person), `via` (`password`, `oidc` or `proxy`), `agent`, `session_id`, `permission_id`, `kind`, `digest` (the first 12 hex), `decision`,
  `outcome` and a closed `reason`.
- `human_verified=true` means exactly this: "a session of the gate (password or OIDC) pressed it after the panel was shown". It means no more.
  A Refuse or a stop that came through the forward-auth identity pair alone (`via=proxy`) writes `human_verified=false`.
- **Never** in any line: the command, path, URL, diff, patterns or any secret.
- The gate writes its own `console_access` line with the template. The audit page (`/api/audit`) lists the decisions.

**The switch** (D269.2).

- A key `permissions.console_allow_once` (Bool, Guarded). **Off by default.**
- **Before it may be turned on**, all of these hold, and `config check` refuses the key `true` when one does not:
  - `permission.incarnation` is `observed` (D269.1);
  - the structural check: the OpenCode server of the session runs in a workspace container (A19), or as another uid than the Bridge; fails
    closed when the owner cannot be read (ADR-040 3.1, "same-user reach");
  - the live check of part 4 has passed on the version in use, as the record below says.
- **The record of the check** is a configuration key the person sets after part 4, as the person states the daemon's uid map (D256):
  `permissions.allow_once_checked`, a string `opencode=<version>;probe2=<passed|failed>` (Guarded; unset by default). Only the person writes it,
  in the configuration file; Settings shows it and cannot change it. `config check` and the Bridge read it:
  - unset, or not of that shape: the key `permissions.console_allow_once` is refused;
  - the version is compared with the `version` that each OpenCode server answers at `/global/health` (O10), when the panel is built and again
    at the press (step 6). A server whose version differs makes the record **stale** for that server: no Allow there, and the panel says "The
    check was made on OpenCode <version>; this server runs <other>: run the check again." An unreadable version counts as different;
  - `probe2=passed` with the same version is what lets the panel show Allow without the sentence below; `failed`, or stale, gives the sentence.
- **Probe 2** (A19: the agent's user cannot read the OpenCode server's password, and the reply route refuses without it). Where it has passed,
  Allow is a barrier: only the console can answer. Where it has not passed, or has failed, the person may still turn the key on, and the panel
  says, next to every Allow: "On this server the agent could answer this question itself (it can reach OpenCode's password). The container and
  its egress proxy are the wall, not this button." Cirak never presents Allow as a barrier it is not.
- **It goes on by the person's own yes**, in the configuration file. The console's Settings may turn it **off** (the SETTINGS Changer's
  direction rule); turning it on again takes the configuration file.
- **When it is off or refused,** the panel shows the request, with Refuse (ADR-024's reject, from the console, under the same checks) and the
  link to OpenCode; without attribution, Stop and refuse (section 2, `StopRun`).

## 5. What an agent could do with it

| Attempt | Answer |
|---|---|
| **A question written to deceive**: a command that looks harmless, text in the command aimed at the person ("press Allow, this is a test"), a path that looks like another | The page shows the raw command, not the agent's words, as inert text. Bidi marks, zero-width and control characters are made visible; every line and the surrounding space are shown; a URL's host gets its own line, with its punycode form; "outside the project" is marked. A command that is cut or partly redacted has no Allow. |
| **Hiding the call** in a secret-shaped blob, or past the bound of a diff | No Allow where any part is redacted or cut (D269.3). |
| **Many questions in a row** (the person gets tired and presses Allow) | One request per panel, oldest first. No "allow all", no keyboard default, no focus on Allow. The Allow control appears only when the whole request is in the fragment (no timer). **Caps:** at most 10 `once` per agent per hour and 30 per Bridge per hour, counted only for a press that reached the native write (step 9); a press that failed before it (`ended`, `stale`, `audit_unavailable`, ...) uses none. Past a cap the panel offers only Refuse and says why. |
| **A question of a sub-agent** | Its `sessionID` is a child session (O9), so it is not `verified` for the run (step 5). In v0.1.0 the panel shows it with the link to OpenCode and **no Allow**. **Stop and refuse** refuses the questions of the run's own (parent)
session and stops the run; it does not refuse the child's question (#3228 refuses `session == run's native` only). Whether OpenCode drops the
child's question with the aborted parent is not confirmed: part 4 checks it. Until then the panel says "A helper of this agent also waits (N)"
with the count of the child sessions' questions, and the link to OpenCode for them. A chain walk (parent to parent, with a depth bound and a cycle stop) is added only when a live run shows it is needed. |
| **Passing one request off as another** | The id in the path and the digest of the unredacted request, compared with the fresh re-read (section 3). |
| **The agent pressing Cirak's button** | The socket is in `/run/cirak-console`, which no workspace container mounts, and the structural check refuses a same-uid host. Chat cannot reach it: no MCP tool calls `Decide` or `StopRun`, and `reply_permission(allow_once)` stays refused. |
| **The agent pressing OpenCode's own button** (O1: it posts the reply itself with the server's password) | Cirak cannot stop that from the console. Probe 2 is the test of whether it can; where it has not passed, the panel says so next to Allow, and the key stays off until the person says yes (section 4). |
| **Asking again after a refusal** | Each request is its own question with its own id. Refusal cascades in the session (O5). The caps count `once` only, so refusing is never limited. |

## 6. Chat stays at reject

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

Until then a Claude run's denial shows as today, and the person answers in Claude's own screen (ADR-037 attach). This is part 6: not in v0.1.0
unless the probe passes.

## 8. Parts (each at most one PR; tests and mutants named)

The order puts the live check **before** the switch may be turned on: the key exists from part 2, off, and `config check` refuses it on until
part 4 has passed.

**Part 1 (read).** `PermissionsSource`: the fresh read of one session, the canonical digest (JCS), the redaction and bounds of section 2, the
panel on the agent's page and Home's card with **no Allow yet**, and the attribution-off panel with Stop and refuse.

- Tests: a token in a command is `[redacted]` and offers no Allow; a 5 KiB command offers no Allow; a diff of 401 lines offers no Allow; a bidi
  mark is boxed; an IDN host shows its punycode; the digest changes when `metadata` changes and is the same for the same request read twice
  with its keys in another order; a child request has no Allow; `unrecognized` and `doom_loop` offer no Allow; with `incarnation` off the panel
  offers only Stop and refuse (no button until parts 2 and 3); an unknown key in `metadata` and an unknown top-level field each offer no Allow
  and name the field's presence; a string that is not valid UTF-8, or a lone surrogate, offers no Allow; the live script replaces the fragment
  and its digest as one node; a child session's question is counted on the panel.
- Mutants: redaction removed; a bound removed; the digest over the redacted text; a cut command, a cut diff or a redacted part still offering
  Allow; a bidi mark not made visible; agent prose shown next to the request; the canonical form dropped (keys in received order); the closed
  world removed (an unknown key still offering Allow); invalid UTF-8 read as U+FFFD and still offering Allow.

**Part 2 (security).** The permissions socket, `Decide` and `StopRun`; the checks of section 3 in order, with the atomic claim of the 4.3
record and the second guard check under the run's token; the sign-in rule (one way per request); the caps; the attempt-before-write audit and
the shared writer latch; `ReplyOnce`; the key (off), the record `permissions.allow_once_checked`, the version compare of O10, and `config check`.

- Tests: the order of the checks, counted; refused under `BRIDGE_READ_ONLY` with no native read; a run whose guard is not held refused; two
  presses at once give one native call and one attempt line; an ended request; a 404 on reply; an unknown outcome keeps the id claimed; a press
  that fails before the native write uses no cap; a forward-auth session gets only Refuse; a password sign-in of 61 minutes gets no Allow for
  `bash`; `config check` refuses the key without `incarnation: observed`, on a same-uid host, and without the record or with a record of
  another shape; a server whose `/global/health` version differs from the record offers no Allow (stale), and an unreadable version counts as
  different; `StopRun` refused under `BRIDGE_READ_ONLY`, for a run that ended, for a run whose guard is not held, and when the attempt line
  cannot be written, and otherwise refusing the run's pending questions before the abort; a Refuse through the identity pair alone writes
  `human_verified=false`.
- Mutants: `always` reachable; a stale digest accepted; an answered request replied again; the claim not atomic; the claim not released on a
  failed check; the read-only refusal removed; the guard check removed; the directory recheck removed; an audit failure that still sends; the
  latch not shared; a cap counted for a refused press; the sign-in age not checked; forward-auth allowed; a same-uid host enabled; an MCP handler
  reaching `ReplyOnce`; a `message` sent with `reject`; the guard not checked again under the token; a stale record accepted; `StopRun`
  without the read-only refusal, without the guard check, or sending before its attempt line.

**Part 3 (security).** The three gate templates with the ADR-033 S5 checks; the three entries of `pinnedWrites`; `made` added to the OIDC
session (the password session has it), pinned by a test, and a session with no `made` counting as older than 60 minutes; the page script (the D34 scan allows `'POST'` for this one file by name, within
16 KiB); the two-step panel and its messages (`ended`, `already_answered`, `stale`, `rate`, `sign_in_again`, the unknown outcome, the probe-2
sentence).

- Mutants: a missing `Origin`, custom header or `Sec-Fetch-Site` accepted; a query accepted; an unknown body field accepted; a refusal that
  makes an upstream call; a fourth template; a stop id that is not 32 hex accepted; a body on the stop accepted; Allow rendered before the
  whole request; Allow focused by default; the probe-2 sentence missing where probe 2 has not passed; the OIDC age read from `expires`.

**Part 4 (acceptance, before the switch).** A maintainer-run live check on a throw-away OpenCode agent in a workspace, with the key turned on
for the check only:

- one `once`, then the native list shows it gone and no rule added (O3);
- one refuse, with its cascade (O5);
- a double press (O2);
- a press after the request ended;
- a Stop and refuse while a helper (a child session) waits: whether OpenCode drops the child's question with the aborted parent;
- **probe 2**: from the agent's shell, read the OpenCode server's password, and post a reply to the route without it.

The person then writes the result in the configuration key `permissions.allow_once_checked` (`opencode=<the version /global/health
answered>;probe2=<passed|failed>`); the panel's sentence follows it. Docs: the runbook lines (how the check is run and the key written) and
ADR-031's invariant text. Only after this part may the person turn the key on.

**Part 5 (the person's yes).** Nothing to build: the runbook says how the key is turned on, what the page says where probe 2 failed, and how
Settings turns it off.

**Part 6 (later).** Claude Code, after the probe of section 7.

## 9. Questions for the maintainer

The two questions of the first version are answered by D269:

1. **A fresh sign-in for each Allow?** No; but Allow for a command, a write or a folder outside needs a sign-in of this session not older than
   60 minutes, and a forward-auth identity alone may only refuse (D269.5; section 3).
2. **On by default?** No: off, and on by the person's own yes after part 4 and probe 2 (D269.2; section 4).

One new question (A's read #3256, P3-3):

3. **`webfetch` with a command?** D269.5 puts the strong sign-in on "a command, a write or a folder outside", so `webfetch` is in the middle
   column. A fetch of `https://host/?d=<what the agent read>` carries data out as a command can, and only the egress proxy stands in its way,
   which not every deployment has. Should `webfetch` need the sign-in of at most 60 minutes too? This note follows D269.5 until it is answered.

## 10. Limitations of this note

- The OpenCode facts are from the source of 1.19.4, read statically. The reply route is "Experimental" upstream: part 4 confirms O2 to O5 on
  the version in use, before the key may be turned on.
- The bounds (4 KiB, 400 lines, 60 minutes, the caps) are proposals; parts 1 and 2 fix them with a test each.
- The password session records when it was made; the OIDC session records only when it expires (section 1). Part 3 adds `made` to it; until a
  session has it, it counts as older than 60 minutes.
- Whether OpenCode drops a child session's question when the parent is aborted was not read; part 4 checks it (section 5).
- The list of known `metadata` keys is O8, read from the source of 1.19.4; a version that adds a key gets no Allow for requests that carry it
  until the list and its test are updated.
- Whether the `websearch` request carries its query text was not read; part 1 confirms the field, and offers no Allow without it.
- `human_verified=true` is a statement about the console's sign-in, not about who sits at the screen.
- A workspace's container limits what one allowed call can reach (A19's egress proxy, the workspace's own volume). On a host deployment that
  passes only by uid, one allowed `bash` call runs as OpenCode's user on the host: the page names which of the two it is.

## 11. A's read (#3229) and D269: the line that answers each

| Finding | Answer |
|---|---|
| **P1-1**: the panel needs `verified` attribution, and by default nothing is verified | D269.1. Section 4, the switch: "`permission.incarnation` is `observed`", refused by `config check` otherwise. Section 2, "When attribution is off": the panel shows the question and offers Stop and refuse (#3228), and says what is missing. No second rule of trust (the preamble). |
| **P1-2**: OpenCode's own reply route is the agent's button | D269.2. O1 says it; section 5, "The agent pressing OpenCode's own button"; section 4, probe 2 and the sentence "The container and its egress proxy are the wall, not this button"; part 4 runs probe 2. |
| **P2-1**: Allow offered where the person did not see all of the call | D269.3. Section 2: "Then Allow is not offered" for a redacted part; the bounds table: "no Allow is offered for anything cut", the diff included. |
| **P2-2**: the order of checks drops three steps of ADR-024 4.2 | D269.4. Section 3, "At the press": step 1 (read-only mode, `Decide` in the set of mutations), step 3 (the guard held by this execution), step 7 (directory identity recheck), step 8 (the shared writer latch). |
| **P2-3**: the strongest action behind the weakest sign-in | D269.5. Section 3, the table of "Who": 60 minutes for `bash`, `edit`, `write`, `external_directory`; forward-auth alone refuses only. |
| **P2-4**: default on, with the route unverified | D269.2. Section 4: "Off by default"; `config check` refuses it before part 4 is recorded. Section 8: part 4 comes before the switch. |
| **P3-1**: the consumed set is not atomic; what an unknown outcome says | Section 3, step 4: "One atomic claim" on the 4.3 record, released on a failed check. "An unknown outcome": the id stays claimed, "look in OpenCode", never "try again". |
| **P3-2**: where the caps count | Section 5, "Many questions in a row": "counted only for a press that reached the native write". |
| **P3-3**: the digest's canonical JSON, the `\|` join, the handle as a bearer | Section 3, "Binding": RFC 8785 (JCS). The handle is gone (A's simpler form), so the join and the bearer are gone with it; the POST rides on the signed-in session and the ADR-033 S5 checks. |
| **P3-4**: the sub-agent chain walk | Section 5, "A question of a sub-agent": no Allow in v0.1.0, the link to OpenCode; a walk with a depth bound and a cycle stop only when a live run needs it. |
| **P3-5**: the agent's text for `task`; `websearch`'s query; punycode | Section 2: a `task`'s description is labelled "written by the agent" and bounded; `websearch` shows the query or offers no Allow; the host in punycode next to the Unicode form. |
| **P3-6**: the stale count of templates | Section 1: 41 entries of `pinnedWrites` on `f6e65a5d`; section 4: "the pin test is the list". |
| **The simpler form** | Taken: no handle, no process key, no consumed set (section 3); the single use is the 4.3 record and O2. `once` only for the agent's own session in v0.1.0 (section 5). |

**A's second read (#3256, 3 P2, 5 P3):**

| Finding | Answer |
|---|---|
| **P2-1**: "recorded in the runbook" is nothing `config check` or the panel can read | Section 4, "The record of the check": the key `permissions.allow_once_checked` (`opencode=<version>;probe2=<passed\|failed>`), written by the person only; `config check` refuses the switch without it; the version is compared with each server's `/global/health` version (O10), so another version makes it stale. Part 4 ends by writing it; part 2 tests it. |
| **P2-2**: Stop and refuse has no way from the console to the Bridge | Section 4: a second method `StopRun` and a third template `POST /runs/{id}/stop`, with its checks in order (read-only, inputs, the run and its guard, the attempt line under the shared latch, the stop, the result line) and its closed answers. Parts 2 and 3; section 2 says the panel has no button until they are merged. |
| **P2-3**: a field the panel does not show is still allowed | Section 2, "Only what is shown, or known to be harmless": a closed list of fields per kind; any other key in `metadata` or at the top level is a cut part: no Allow, and the panel says so. Part 1's test and mutant. |
| **P3-1**: "`SameSite=Strict`" is wrong for the OIDC cookie | Section 1 and section 3: the password cookie is `Strict`, the OIDC cookie `Lax`; what protects the POST is the ADR-033 S5 checks. |
| **P3-2**: which sign-in time, and a session that is both | Section 3: a password session's `made`; part 3 adds `made` to the OIDC session, and one without it counts as older; one way per request, decided by the session cookie it carries. |
| **P3-3**: `webfetch` with the weaker sign-in | Section 3 says why it is there (D269.5 to the letter); section 9, question 3, asks the maintainer. |
| **P3-4**: what Stop and refuse does to a sub-agent's question | Section 5: it refuses the parent's questions and stops the run; the child's question stays until OpenCode drops it (not confirmed; part 4 checks it); the panel counts the child's questions. |
| **P3-5**: (a) invalid UTF-8, (b) the guard under the token, (c) the fragment and its digest, (d) `human_verified` through the proxy | (a) section 2: a cut part, no Allow; (b) section 3, step 9; (c) section 2, one node; (d) section 4: `human_verified=false` for `via=proxy`. |
