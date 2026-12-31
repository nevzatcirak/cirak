# ADR-031: Remote operator console (dashboard + session timeline + web VS Code behind forward-auth, GitHub OAuth)

Date: 2026-12-01. Status: **ACCEPTED (D44, 2026-12-01)** (maintainer direction D43, 2026-12-01; task #692; maintainer
decision D44, 2026-12-01, accepted this document and decided the questions of section 9 as recommended, see the issue
#117 comment 7320027715). The acceptance changes the status line, section 9 (now the D44 decisions), the carried list at the end of section 8
and a few wording fixes (source count, one exact quote, the item state time) only; no recommendation, slice, bound,
source definition or cursor rule differs from the revision 5 text reviewed in #733. This document changes no code, no
deployment and no other ADR; every amendment it asks for (ADR-023 T11: one more `Source` reader; ADR-023 section
1.1: a `seq` on audit-ring entries and the `prompt_bytes` attribute) takes effect only when a slice of section 8 is
merged. ADR-023 section 2 is **not** amended: option (b) leaves the dashboard's own listener rule alone.

**Revision 2 (2026-12-01, task #703)** answers reviews #698 (B, FAIL: P2-A cursor identity, P2-B Origin policy, 18 P3s)
and #699 (C, PASS-WITH-NITS, 12 P3s). **Revision 3 (2026-12-01, task #713)** answers re-reviews #711 (B, FAIL: the
effective-time cursor is not append-stable) and #712 (C, FAIL: the effective time is a prefix maximum that cannot be
computed inside the read bounds): the ordering and the cursor of section 4 are **redesigned** (per-source position
anchors, no effective time). **Revision 4 (2026-12-01, task #720)** answers re-reviews #718 (B, FAIL: `pos` was not
unique for diffs and markers and the index fallback was not append-stable) and #719 (C, PASS-WITH-NITS): every
timeline item now has a unique position, the native source is paged by message ID through the existing `HistoryPage`
with an ID-located anchor, and the first page captures a high-water mark per source. **Revision 5 (2026-12-01, task
#730)** answers re-review #725 (B, FAIL: source E invented three states per execution that `Source.Executions()` does
not provide): executions and their markers are **one snapshot item per execution**, with no transition history. The disposition of every finding is
in the PR report; the text changed only where a finding needed it. D44 (2026-12-01) accepted the recommendations of this ADR, and **revision 6 (task #737)** records the acceptance in the
status line and in section 9, with the wording fixes of re-review #733 (the source count, the exact server-instruction quote, the item's state time);
**revision 7 (task #743)** answers re-review #740 (B, P2: the acceptance commit had also changed the section 4 cursor
rule): the section 4 native-paging text is **restored to the revision-5 text reviewed in #733**, and the window-shrink
refinement is recorded as a carried design item of section 8; no design changed.

**Maintainer direction D43 (2026-12-01):** see the dashboard through `nevzatcirak.com`; see every stage of the chats
in a proper interface; open the repository a session works in with an online VS Code; "do from the browser what I do
on my own machine". Maintainer decisions of the same day: **oauth2-proxy with GitHub** (Traefik forward-auth, only the
maintainer's GitHub account; GitHub MFA is a setting of that account, see section 7), **code-server** as a service of the `cirak` user, **separate hosts**:
`console.nevzatcirak.com` (dashboard), `code.nevzatcirak.com` (code-server), `cirak.nevzatcirak.com/mcp` unchanged.

## 0. Summary of the recommendations

1. **Exposure.** The dashboard keeps its `0700` Unix socket and gains **no** non-loopback listener. A small separate
   gate, `cirak console serve`, listens on the private address with TLS, accepts only GET/HEAD for a closed path set (plus, since the ADR-033 S5 amendment below, exactly two POST templates),
   is started only with TLS, requires **three per-request checks** (Host and Origin, a shared-secret header, a non-empty
   allowlisted identity pair) and reverse-proxies to the socket (section 2).
2. **Identity.** The identity is read only after the gate passed; the allowlist is Cirak's own config, independent of
   oauth2-proxy's; every request is audited as who, when, which page template, outcome, never content (section 3).
3. **Timeline.** One page per session merges **three item sources** (the audit ring, the native messages and the executions; the table of section 4 has seven rows, some of them nested lines) plus a first-page working-tree header, newest first, each source in its own order, with a
   cursor made of per-source positions (never of times) over **unique item positions**; data the Bridge already holds or reads read-only; redaction and
   bounds reuse the dashboard's (section 4).
4. **Open in VS Code.** A link built only from the admitted session root; code-server keeps **its own password** as a
   second factor (not `--auth none` alone), because it is a shell as the `cirak` user (section 5).
5. **Split.** Code, config keys and docs in cirak; oauth2-proxy, Traefik, firewall and the code-server unit in
   ix-deployment, prepared by the desk (section 7).
6. **Five slices** with RED-first tests and mutants (section 8).

## 1. Context (verified against `main` `c009d63`, 2026-12-01)

- The dashboard is read-only (`GET`/`HEAD` only), served from the Bridge process on a `0700` Unix socket or on a
  loopback TCP address, with no authentication by design (ADR-023 section 2 recommendation (a'), D17 Q1, A1, D28/D34;
  `internal/dashboard/handler.go:68-100`). Its address validation refuses every non-loopback host
  (`internal/dashboard/config.go` `ValidateAddr`), its Host allowlist is `localhost`, `127.0.0.1`, `[::1]`
  (`handler.go:39-40`) and a request that carries an `Origin` is refused on the socket (`handler.go:153-160`).
- Its `Source` interface is closed and pinned by a test (T11): `Sessions`, `SessionDetail`, `SessionTurns`, `TurnDiff`,
  `WorkingTreeDiff`, `Executions`, `Health` (`internal/dashboard/source.go:174-196`).
- The live remote pattern is: Bridge on `172.18.0.1:<port>` with verified backend TLS, `hb-firewall --instance`
  (ix-deployment PR #5: instances `hb` 8443, `cirak` 8444) and a Traefik file-provider route
  (`docs/deploy/TRAEFIK_PRIVATE_BACKEND.md`; Traefik v2.11.46, operator-verified 2026-10-24, not retested here).
- What Cirak sees of a conversation: **every MCP call** (the audit ring: `guard_release`, `prompt_submission`,
  `interrupt`, `session_create`, with `session_id`, `execution_id`, `principal`, `outcome`, `error_code`;
  `internal/dashboard/audit.go:29-50`, `auditview.go:12-50`) and the **native** session state (messages, parts,
  diffs, executions, liveness, permission waits). **The text a person types in Claude Chat is not visible to Cirak**
  until it arrives as `send_prompt`; the page must say so rather than imply a full chat transcript.

## 2. Exposure model

### Options

| Option | What it is | Verdict |
| --- | --- | --- |
| (a) | The dashboard itself binds a private address with TLS like the Bridge; ADR-023's "never non-loopback" rule is amended for `remote` + TLS + explicit opt-in. | **Not recommended.** It changes the one fence that makes the dashboard safe to ship without credentials (the `0700` directory or loopback) and puts auth parsing inside the process that holds the writer state, the tokens and the OpenCode client. |
| (b) | The dashboard stays on its Unix socket. A tiny authenticated gate in Cirak (`cirak console serve`) listens on the private address and proxies to the socket. | **Recommended.** The dashboard's fence is untouched; the gate is a separate process that can be read in one sitting and fuzzed; a gate **logic** bug cannot reach writer state, only the read-only socket. Code execution in the gate is another matter: the gate, the Bridge and code-server all run as the same `cirak` uid, so the real boundary is forward-auth + the gate secret + code-server's password, not the process split. |
| (c) | Traefik talks to the Unix socket directly (no gate). | Rejected: Traefik cannot reach a `0700` user socket across users and containers without widening the directory, and nothing would enforce the second defence layer. |

### Gate behaviour (`cirak console serve`, a separate process, same binary)

- Listens on `console.listen` (an RFC1918/ULA address, same address policy as `CIRAK_LISTEN`: no wildcard, no public,
  no name) with TLS (`console.tls_cert`, `console.tls_key`); it refuses to start without both. The Traefik backend
  transport verifies the certificate (`serversTransport`), as for the Bridge.
- Methods: `GET` and `HEAD` only (anything else is `405`; **amended by ADR-033 S5: `POST` on exactly two templates when `console.projects_socket` is set, see the amendment at the end of section 6**). **No request may carry a body**: the gate refuses with `400`,
  before any upstream call, when `r.ContentLength != 0` on every protocol, **or** `r.Body != http.NoBody` on HTTP/1
  only (a Go HTTP/2 server supplies a synthetic body even for END_STREAM), **or** a `Transfer-Encoding` or an `Expect`
  header is present. The test is on the request object, not only on headers, because an h2 `GET` with DATA frames and
  no `content-length` arrives with `ContentLength == -1` and no `Transfer-Encoding` header; S1 sends such a request.
  *Correction (from #763/#764 S1 reviews; no design change):* the HTTP/1-only condition on `r.Body` is the rule S1
  implements; applying it to HTTP/2 would refuse every request.
- **Paths.** An explicit allowlist generated from the dashboard route table plus the new timeline routes and the
  per-item expand route (section 4). The **raw** request target is matched (`r.RequestURI`, which must start with `/`, so an
  absolute-form target is refused, and `r.URL.EscapedPath()`): the path must satisfy `path.Clean(p) == p` and contain no
  `%2f`, `%2F`, `%2e`, `%2E`, `%5c`, `%5C`, `%25`, `%00`, backslash or `;`, otherwise `404`; the upstream request is
  **built from the matched route and its validated parameters**, never from the raw string. Anything else is `404` before
  any upstream call.
- **Three gates, all required, evaluated in this order, every failure `403` with a fixed body and no echo:**
  1. **Host and Origin.** Exactly one `Host` header, compared **byte-exact, lower-cased, without a port and without a
     trailing dot**, with an entry of `console.hosts` (entries are stored lower-case; default none: the gate does not
     start without them). The dashboard socket applies no Host allowlist (`handler.go:118-120`), so this is the only Host
     check. **Origin rule, by method:** for `GET` and `HEAD` an **absent** `Origin` is allowed (browsers omit it on
     same-origin navigations, and these methods change nothing), and a **present** `Origin` must be exactly
     `https://<that host>` (so a foreign origin, `null`, `http://<host>`, a value with a port or a second `Origin` header
     are all `403`); any other method is `405` before the Origin is looked at, so no state-changing request exists in v1.
     If a state-changing route is ever added, its `Origin` is **required** and exact. The gate removes `Origin` before
     the upstream call (the dashboard socket refuses any `Origin`).
  2. **Shared secret header** `X-Cirak-Console-Gate`: compared in constant time with the secret read from
     `console.gate_secret_file` (opened with `O_NOFOLLOW`, which covers only the last path component, so **every ancestor
     directory** must be owned by root or the service user and not group- or other-writable (unless it is sticky and
     root-owned); the residual of a same-uid replacement of the file is the trust domain itself and is accepted; `fstat` must show a regular
     file, mode `0600` and the service user as owner; never an environment variable or argv value; at least 32 random
     bytes, injected at deploy time and never committed; read **once at start**, so a rotation is a file replacement
     followed by a gate restart). A missing, empty or wrong value is refused **before** the identity headers are looked at.
  3. **Identity pair** (section 3): `X-Auth-Request-User` **and** `X-Auth-Request-Email`, both present, non-empty and
     matching the allowlist.
- The gate strips every inbound `X-Auth-*`, `X-Cirak-*`, `X-Forwarded-*`, `X-Real-IP`, `X-Original-URL`,
  `X-Rewrite-URL`, `Forwarded`, `Cookie`, `Authorization` and `Proxy-Authorization` header, and every header named by a
  `Connection` header, before the upstream call, and sends two headers of its own, `X-Cirak-Operator`, for display, and `X-Cirak-Lang`, one closed word (`en` or `tr`) chosen from the `cirak_lang` cookie and `Accept-Language` (LANG-1, D209). The
  proxy is built with `httputil.ReverseProxy.Rewrite` (not the deprecated `Director`): Go removes hop-by-hop headers
  **after** `Director` returns, so a client `Connection: X-Cirak-Operator` could delete the gate's own header; S1 tests it.
  The dashboard on the socket never trusts the header for access control (the socket's `0700` directory is the fence); it
  only displays it.
- Response headers add `Cache-Control: no-store` (repository content), `Referrer-Policy: no-referrer`,
  `X-Content-Type-Options: nosniff`; the dashboard's CSP (ADR-023 A1.6) is kept.

### Why a shared secret and not mTLS (and the one thing the secret does not prove)

- **Chosen: shared secret header injected by Traefik.** One value, one file on each side, rotated by replacing both and restarting the gate (a short `403` window while they differ);
  Traefik's `headers` middleware `customRequestHeaders` overwrites an identical client header ("Custom headers will
  overwrite existing headers if they have identical names", Traefik v2.11 headers middleware page, read 2026-12-01).
- **Alternative: mTLS** from Traefik (`serversTransport.certificates`). Stronger because no secret sits in a route
  file, but it adds a client CA, two certificate lifetimes and a `ClientCAs` path in the gate. Kept as the option for
  the maintainer to prefer (not chosen: D44 Q1); the gate's three checks would become "client certificate, identity pair,
  Host".
- **What the secret does not prove.** It proves the request went through the Traefik **router** that carries the
  `headers` middleware; it does **not** prove that router also carried `forwardAuth`. A route built without the
  forward-auth middleware but with the secret header would let a client supply its own `X-Auth-Request-*` pair that
  matches the allowlist (the allowlist values are the maintainer's email and login, which are not secret). This is the
  residual risk of recommendation 1; it is why (i) the secret is bound to the **same middleware chain** in the
  prepared ix-deployment change, with the chain declared once and used by both routers, and (ii) the acceptance
  checklist of section 7 includes the negative test "send a forged identity pair to the route with no session cookie".
- **Preferred delivery, to be proven by the acceptance checklist: the secret travels with the auth response.** Review #699
  read the oauth2-proxy alpha configuration: `injectResponseHeaders` accepts a header value "from either the
  authenticated user's session or from a static secret value" (`secretSource`, base64 `value` or `fromFile`), and the
  Traefik v2.11 `forward.go` source runs `req.Header.Del` on **every** name listed in `authResponseHeaders` before copying
  the auth response's value (so a client-sent copy of a listed header is removed even when the auth response omits it).
  With the gate secret returned by the auth hop and listed in `authResponseHeaders`, a router **without** forwardAuth
  never carries the secret at all, and the "route built without forward-auth" residual above disappears. Costs: the
  alpha configuration is declared incompatible with the legacy `--set-xauthrequest` flag (the identity headers then come
  from `injectResponseHeaders` too), so the desk moves oauth2-proxy to the alpha configuration. Until the checklist
  proves it on the real stack the **fallback** (the `headers` middleware above, with its residual) is what the gate
  supports; the gate itself does not care which one delivers the header. **Auth-only deployment (precondition):** the
  secret must come from the **auth-only** oauth2-proxy endpoint that forwardAuth calls (`/oauth2/auth`, which answers
  only 202 or 401); an oauth2-proxy instance that also proxies the application would decorate **client** responses with
  `injectResponseHeaders` too (review #711), so such an instance never delivers the secret. Whether oauth2-proxy limits
  the static header to a successful (202) answer is UNVERIFIED: acceptance items 9 and 10 prove it. The secret's value lives only in the deploy-time
  configuration of the auth hop or the middleware (never committed), and the Traefik API and dashboard must not expose
  the dynamic configuration.

### Documented behaviours the design depends on (sources, read 2026-12-01 by web fetch; output treated as data)

- Traefik forwardAuth v2.11 (`https://doc.traefik.io/traefik/v2.11/middlewares/http/forwardauth/`): "If the service
  answers with a 2XX code, access is granted, and the original request is performed. Otherwise, the response from the
  authentication server is returned." `authResponseHeaders` copies headers from the auth response onto the forwarded
  request, "replacing any existing conflicting headers". **The page does not say whether a client-sent header of the same name
  is removed when the auth server does not return it; the Traefik v2.11 source does** (review #699, `forward.go`: an
  unconditional `req.Header.Del` for every name in `authResponseHeaders`, then a copy if present), on a router that has
  forwardAuth. The gate still requires **both** identity headers non-empty, and the section 7 negative test stays
  mandatory for every router that carries the secret. Underscore and dot aliases of header names (`X_Auth_User`) are only
  safe when the entry-point `aliasHeadersStrategy` option is set (same source file). `trustForwardHeader` and
  `forwardedHeaders.trustedIPs` at the entry point are how `X-Forwarded-*` are trusted; the gate ignores them.
  `maxResponseBodySize` exists in v2.11 and defaults to unlimited; set it. `tls.insecureSkipVerify` must stay `false`.
- oauth2-proxy (`https://oauth2-proxy.github.io/oauth2-proxy/configuration/overview`, `.../providers/github`; docs
  version 7.15.x, 2026): `--set-xauthrequest` sets `X-Auth-Request-User`, `-Groups`, `-Email` and
  `-Preferred-Username` response headers (`-Access-Token` only with `--pass-access-token`; do **not** pass the access
  token). `--reverse-proxy` makes it trust `X-Forwarded-*`, and `--trusted-proxy-ip` defaults to everything, so set it
  to the Traefik address. `--trusted-ip` "is an authentication bypass, not a list of trusted reverse proxies": it must
  stay unset. **The GitHub provider has no documented "one user only" option**: `--github-user` is an allow-list
  **addition** ("to allow users to login by username even if they do not belong to the specified org and team"); the
  documented restrictions are an org/team or `--authenticated-emails-file` ("one per line"; a one-line file restricting
  to one person is my **inference**, not a documented rule). What
  `--github-user` does when it is the only restriction is **not documented**; do not rely on it. Cookie options:
  `--cookie-secure` (default true), `--cookie-httponly` (default true), `--cookie-samesite` (`lax`, `strict`, `none`;
  default empty), `--cookie-name` (default `_oauth2_proxy`; the page recommends a `__Host-` or `__Secure-` prefix with
  secure cookies), `--cookie-expire` (default 168 h), `--cookie-domain`, `--whitelist-domain`. The GitHub provider
  (source, review #699) takes the email only when it is **verified and primary** and leaves it empty otherwise, which the
  gate refuses.
- The oauth2-proxy endpoints page documents `/oauth2/auth` as returning only "a 202 Accepted response or a 401
  Unauthorized response" (reviews #711 and #712; my first revision wrongly said that page answered 404), so a Traefik
  forwardAuth hop sees **`401`**, not `302`, unless the deployment adds an error-redirect to `/oauth2/start`; no Traefik
  example is on that page (UNVERIFIED: the ix-deployment PR supplies and tests one).

## 3. Identity and audit

- **What is consumed.** `X-Auth-Request-User` and `X-Auth-Request-Email`, only after gates 1 and 2 passed. The
  identity is the pair; both must match **the** entry of `console.allowed_identities` (a JSON array of
  `{"user": "<github login>", "email": "<primary email>"}` objects. **v1 allows exactly one entry** (D43: the maintainer
  only); the array shape is kept so a later ADR can allow more; zero or more than one entry refuses to start, and an
  empty list never admits anyone).
  The allowlist is **Cirak's own**: oauth2-proxy's configuration is not trusted to be the only barrier.
  Rationale (an **assumption** about GitHub, not read in GitHub's own documentation): a login can be renamed and the
  old name re-registered by someone else, while the email is verified; the oauth2-proxy GitHub provider source (review
  #699) does take the email only when it is verified and primary. Requiring both narrows the risk; the match rule was
  decided in D44 Q3.
- **Shown in the UI.** The top bar shows the identity (`user`, taken from the gate's `X-Cirak-Operator`, display only,
  escaped; nothing is shown when the header is absent, which is the loopback case) and a "signed out at the proxy" hint
  (a link to the oauth2-proxy sign-out URL from config, `console.signout_url`, https only). Slice S2 tests the rendering
  (escaped, absent without the header).
- **Audit (journal, not the dashboard ring).** The gate is a separate process, so it writes **its own** structured
  journal line per request (the same slog shape as the Bridge's AUDIT-01 lines) and does **not** write the Bridge's
  in-memory audit ring; the v1 amendment of `auditEvents`/`auditAttrs` that the first revision proposed is **withdrawn**
  (the ring would show a label nobody can emit into it). Line schema: `event=console_access`, `operator` (the login, or
  empty when refused before identity), `route` (the **path template**, e.g. `/session/{harness}/{id}/timeline`, never the
  raw URL or query), `outcome` (`allowed` or `refused`), `reason` for a refusal (`host`, `origin`, `secret`, `identity`,
  `method`, `body`, `path`, `rate`) and, **for an allowed request only**, `session_id` of a session route (so "who
  viewed which session" is recoverable; a refused request never logs a session id). **No content, no query values, no
  header values.** Showing these lines in the dashboard (an admin-socket read) is a later, separate amendment,
  UNVERIFIED.
- **Rate and size.** The gate applies a failure budget **per TCP peer** (10 refusals per minute, then `429` for a
  minute). *Correction (from #763/#764 S1 reviews; no design change):* the budget counts **authentication refusals**
  only — host, origin, secret and identity — and a path, method or body refusal is not an authentication failure (a
  browser's `/favicon.ico` behind the one Traefik peer must not lock everybody out). Behind Traefik every request's
  peer is Traefik, so in the intended deployment the budget is effectively global and protects against **direct access
  attempts to the private port**, not against one client on the Traefik path; the gate ignores `X-Forwarded-*` for
  this. The dashboard's existing limits
  apply upstream (eight requests at a time, five seconds).

## 4. Session timeline ("every stage of the chats")

One page per session, `GET /session/<harness>/<id>/timeline?before=<cursor>&limit=<n>` (HTML) and
`GET /api/session/<harness>/<id>/timeline?...` (JSON twin), both through the same `Source` and redaction as the rest of
the dashboard. Only an **admitted** session (one `Sessions()` lists) has a timeline: an unlisted one is `404` before any
native call (ADR-023 T4), and `directory`/`workspace` query values sent to OpenCode are the ACL-validated root only.

### Items, in one ordered list (each carries `source`, `kind`, `time`, `time_source`, `id`, `pos`)

**Sources and positions.** There are **three item sources** (A, N and E) and, for the first page only, the working-tree header W, which is not an item (the table below has seven rows, some of them nested lines of a message or an execution item); each has its own clock-free **position key** `pos`, a strict
total order in which **no two items of one source share a `pos`** (revision 4; revision 3's message-only position for
diffs and the "state ordinal" for executions and markers were not unique, and `Source.Executions()` gives no state history). `id` is the item's stable name. The wall-clock `time` of an
item is display only: no ordering, no cursor and no test of a boundary depends on it.

| Source | `pos` (unique per item) | Items |
| --- | --- | --- |
| **A. audit ring** | `seq`: a new monotonic counter assigned **at append** (a `uint64` field on the ring entry, written by the Bridge process; a decimal **string** on the JSON wire, so a JavaScript client cannot lose precision above 2^53) | row 1 |
| **N. native messages** (one source for user messages, assistant messages and their parts) | the **native message ID**; the order is the **native list order** (chronological, oldest first, as `GET /session/:id/message` and `HistoryPage` return it: stated by the MCP server instructions (`internal/mcp/server.go:379`): "The installed legacy API returns messages chronologically within a page and before continues toward older messages; other harness versions may differ"; UNVERIFIED for 1.19.4, recorded by S3 step 0; no repository reader depends on it), emitted newest first | rows 2, 3, 4 (a message is **one item**, its parts are nested lines), and row 5 (the diff summary of a user turn is a line of that user message's item, from its `info.summary.diffs`) |
| **E. executions** | the execution's **insertion index**: a counter the manager assigns at creation (an **S3 requirement**, added if the manager does not already expose one; memory only, covered by the generation token). **One item per execution**, unique by construction | rows 6 and 7 together: the execution's **current state at read time**, exactly one of the manager's real states (`submitting`, `running`, `waiting_for_permission`, `unknown`, `completed`, `failed`, `interrupted`, from `Execution.State`) with its `Started`/`Updated`/`Ended` times, and, nested in the same item, the liveness block and the permission wait **if** the dashboard holds them for that execution (the fixed sentences only). There is **no state history**: `Source.Executions()` returns one current record per run (`internal/execution/dashboard.go:41-71`, `manager.go:59-99`), and the item says "state as of the page that emitted this item" and shows the item's own `Updated` time |
| **W. working-tree diff** | none: it is **not a timeline item**; it is a header block on the **first page only** (no cursor), labelled "working tree, not per turn" | the `/vcs/diff` summary |

`id`: `audit:<seq>`, `<message id>`, `<execution id>`; a nested part or file line is
addressed as `<message id>:<part id>` or `<message id>:<file>` (the expand route below). A message item is **atomic**:
its nested lines are capped (at most 50 parts and 100 diff files shown, "N more, expand"), its text at 8 KiB per text and
64 KiB per item, so one item always fits the 512 KiB page cap and a page ends **before** an item that would exceed it
(a page may hold fewer than `limit` items and still carries a cursor).

| # | Item | Source (exact) | What is shown |
| --- | --- | --- | --- |
| 1 | MCP call from Chat | the audit ring `AuditSource` (`prompt_submission`, `interrupt`, `guard_release`, `session_create`) filtered by `session_id` | the event, outcome, error code, principal, `execution_id`; **the shape of the arguments, never values**: for `send_prompt` the prompt **length in bytes** (a new integer attribute `prompt_bytes` on the existing `prompt_submission` audit line and in `auditAttrs`, added by slice S3 with a test that the line still carries no prompt text; ADR-023 section 1.1 amendment) and whether an idempotency key was present (the existing `idem` tag); nothing of the prompt text (the prompt text itself is shown as item 2 when the harness stored it). |
| 2 | Native user message | OpenCode `GET /session/:id/message` (`info.role == "user"`), Claude: the ADR-021 history store | the text, redacted and bounded |
| 3 | Native assistant message | the same route (`info.role == "assistant"`) | the text parts, redacted and bounded |
| 4 | Tool part | the `parts` of a message (`type` tool: read, edit, bash, ...), **nested in its message item** | the tool name and the state; the **title** (often the command line) passes the redactor and is **collapsed** for `bash`; **no tool output** by default: an output is available behind a per-item expand (route `GET /session/<harness>/<id>/timeline/item/<message id>[:<part id>]`, in the gate's path allowlist, same redactor and byte cap) |
| 5 | Diff summary of a turn | the user message's `info.summary.diffs` (ADR-023 section 1.2: present means computed, absent means not computed), **no extra native read**; the patch only through the existing diff view (ADR-023 section 5.2) on demand | file, status, additions, deletions (at most 100 files, then "N more"); "diff not computed" when absent |
| 6 | Execution (current state) | `Source.Executions()` of the session: **one item per execution**, its state at read time (one of the seven real states) with the execution id | state words from the fixed label maps; "state as of the page that emitted this item" with the item's own `Updated` time, never a transition history |
| 7 | Liveness or permission marker | the ADR-017 report block and the permission wait already on the detail page (`liveness.go` `reportView`, `permView`), **nested in the execution's item** (row 6), not separate items | "no progress for N", "awaiting a human", "native unavailable since"; the fixed sentences only |

### Ordering rule and cursor

The page is a **newest-first stream merge by heads**. Each source is a sequence ordered by its own `pos`; the page
repeatedly emits the **head** (the newest not yet emitted item) of whichever source has the head with the largest
`(own time, source rank, pos)`, where the source rank is A, N, E and `own time` is only the tie-break between
**different** sources' heads. Items of one source are therefore emitted in exactly their `pos` order **whatever the
clocks say**, and the cross-source interleave is a presentation rule, not a causal order (a legend says so, and that
equal seconds are ordered by rank). No effective time exists (revisions 1 and 2 withdrawn).

**Cursor (one definition).** `before=<cursor>` is an opaque base64url token (at most 4 KiB, validated: length,
charset, decoded fields) holding `{g, s}`: `g` is the **generation token** of the Bridge process (a random 64-bit value
chosen at start, because the audit ring, the execution records and their positions are memory only), and `s` maps each
source to `{hw, a, h}`:
- `hw` is the source's **high-water `pos` captured when the first page was produced** (the newest item that existed
  then); a later page emits only items with `pos <= hw`, so an item that appears after page 1 in a source that had
  emitted nothing yet can never show up on a later page either. A source that was **empty at page 1** has
  `hw: null`, which means "emit nothing for this source on any later page" (it never means "no upper bound"); the
  cursor decoder rejects a missing `hw` as malformed (`400`);
- `a` is the `pos` of the **last item the previous page emitted from that source** (absent until it has emitted one);
  the next page continues **strictly below** `a`, in the source's own order;
- `h` (source N only) is the **native history cursor** (`HistoryPage`'s `before`, validated by `ValidCursor`,
  at most 2 KiB) of the window that contained `a`, so a resume re-reads **that window** rather than the newest.

**Native source N, exactly.** A read is `HistoryPage(limit 200, before=h)` (the client caps a page at 200 messages, `HistoryPage` at `client.go:320-339`, and a response at 8 MiB, `doHeaders` at
`client.go:216-221` with `ErrResponseTooLarge` at `:126`; the first page uses `before=""`). **A window can itself
exceed 8 MiB** (large tool parts): on `ErrResponseTooLarge` the read is retried with `limit` 100, then 50, then 25
(each retry is one of the page's reads); if even the smallest window is too large, source N is "unavailable: a message
window exceeds 8 MiB" for that page and the other sources are served, never a partial read. The anchor is a message **ID**,
located **by lookup in the window just read**, never by a stored index: the page continues with the messages that are
older than the anchor in that window, and when the window is exhausted it continues with the window's own returned
next cursor. If the anchor ID is **not found** in the window (the message was reverted or deleted, or more than 200
messages arrived above it while `h` was empty), the source ends with one explicit gap marker "history moved, reload the
first page" and nothing is guessed; an index fallback does not exist. No assumption that message or part IDs sort is
made: the native list order is the order, and S3 step 0 records that the list is chronological (no repository reader
depends on it today: `UnfinishedAssistant`, `client.go:88-95`, scans a whole page and is order-independent).

So the properties hold per source:
- **append-stable:** a **new item** (a new audit entry, a new message, a new execution) has a `pos` above `hw`
  (captured at page 1), so it is never shown on a later (older) page and never moves an anchor; a refresh of the
  first page shows it. No already-returned item can reappear. A **change to something already emitted or to an older
  item** (new parts on an emitted message, a state change or a new liveness or permission block on an older
  execution) creates **no new item and no new `pos`**: an item not yet emitted is read as it is at its own read time
  (so page 2 may show an older execution in a newer state than page 1 showed another one), an item already emitted is
  never re-emitted; the item says "state as of the page that emitted this item" and shows its own `Updated` time, so a later page never presents an earlier state as current;
- **rotation-stable:** an anchor below the oldest retained ring entry makes source A emit one explicit **gap marker**
  ("N older audit events have rotated out of the ring (seq a to b)") and end; nothing is skipped silently;
- **restart-safe:** a cursor whose `g` is not the current generation is refused `400 cursor_expired` and the client
  restarts from the first page;
- **clock-independent:** the cursor holds no time, so a clock step back changes nothing;
- a bad token is `400`; the cursor carries no secret and no session content (only IDs, counters and a native cursor);
  forging it only changes where a read-only view that the same operator may see resumes.

**Read bounds, restated.** A page needs **no native read** for sources A and E (memory); source N needs one
`HistoryPage` read of the window, plus at most **three more** window reads when the anchor or the page is deeper than
one window; the working-tree diff is **one** read and only on the first page; per-turn diff lists come from the
messages already read (no extra read). So at most **5 native reads per page**, no read of a whole list (a long session
is paged; a single window over the cap is the stated residual above), and no source is read from its start to compute anything.

**PROPOSED amendment (slice S3, 2026-12-02; NOT implemented, NOT accepted; own review required; only the desk under D19 or the
maintainer can accept it; until then the "Native source N, exactly" rule above stands as written and S3 implements it
as written).** *Problem (#733 P3-2 / #740 P3-2):* after a window shrink (`limit` 100, 50 or 25) a successful smaller
window may simply not contain the anchor message although the anchor still exists further down the list, and the rule
above would then report a false "history moved". *Proposal:* when the anchor is not found in a window that was read at a
shrunk size, do not stop: page down through that window's **own returned cursor** (the `Next` of the shrunk read), one
shrunk window at a time, and look for the anchor ID in each, spending reads from the same budget of five; the anchor is
declared vanished ("history moved") only when a window whose cursor is empty (the oldest) or the budget is reached
without containing it, and in the budget case the source ends with the explicit marker "history window too large to
resume, reload the first page" instead. *Which cursor becomes the next page's `h`:* the cursor that was passed to the
read of the window that CONTAINED the last emitted item (the same rule as today, applied to the shrunk window), never
the cursor of a window that was only skipped over while searching. *Tests to add if accepted:* a session of 200 messages
whose full window exceeds 8 MiB, read with the shrink, with the anchor in the OLDER half (so the first shrunk window,
the newest 100, does not contain it): the page continues from the anchor with no duplicate and no gap; the same with the
budget exhausted (the explicit marker, never a guess); an anchor that really vanished (the marker). *Mutant to add:* the
search stops after the first shrunk window (a false "history moved"). *Cost:* up to three extra window reads on the
rare page that both shrinks and resumes, inside the existing budget of five.

### Pagination, bounds and redaction

- Cursor pagination (above), newest first with `limit` (default 50, maximum 100); a response cap of 512 KiB; a
  per-text cap of 8 KiB with a "truncated, N bytes more" marker; at most 5 native reads per page request (see "Read bounds"); an item is atomic (see "Sources and positions"). A source that fails shows "unavailable" **for that source** and the
  rest of the page is served (the dashboard's `503` is only for a total failure).
- Redaction: every text item passes `Redactor.Redact` (the built-in list plus `CIRAK_DASHBOARD_REDACT_EXTRA`) **before**
  truncation, so a pattern cannot be split by the cut. The redaction count is shown per item. The page states
  "redaction is a convenience, a secret that matches no pattern is still shown" (as DASHBOARD.md already says); this
  surface is **remote**, so the rule is stricter than for the socket: tool outputs and `bash` command text are
  collapsed by default.
- **Interface additions (amendment of T11, proposed):** `Source` gains exactly one reader,
  `SessionTimeline(ctx, harness, id string, page TimelinePage) (Timeline, error)`; the method-set test is updated in
  the same slice, and a test still proves that no method of `Source` mutates.
- **S3 step 0 record (2026-12-02; read-only fetch of the upstream source at the release tag `v1.19.4`, output treated as data;
  fixture `internal/adapters/opencode/testdata/messages_parts_1_19_4.json`, hand-written from it, NOT captured from a live
  server).** *Part union* (`types.gen.ts`): every part has `id`, `sessionID`, `messageID`, `type`; the variants are `text`
  (`text`, optional `synthetic`, `ignored`, `time`), `reasoning` (`text`, `time`), `tool` (`callID`, `tool`, `state`), `file`
  (`mime`, `filename?`, `url`), `subtask`, `step-start`, `step-finish` (`reason`, `cost`, `tokens`), `snapshot`, `patch`
  (`hash`, `files[]`), `agent`, `retry`, `compaction`. *Tool state:* `pending` has only `input` and `raw`; `running` has `input`,
  optional `title`, `time.start`; `completed` has `input`, `output`, `title`, `metadata`, `time{start,end}`; `error` has
  `input`, `error`, `time{start,end}` and **no** `title` or `output`. The timeline therefore treats `title`, `output` and
  `time` as optional and never assumes them. *Message info:* a user message has `role`, `time.created`, `agent`,
  `model{providerID,modelID}` (nested) and optional `summary{title?, body?, diffs[]}` with `FileDiff{file, before, after,
  additions, deletions}` and **no `status` field at this tag**; an assistant message has `time{created, completed?}`,
  `parentID`, flat `modelID`/`providerID`, `path{cwd,root}`, `finish?`, `error?`, and `summary` is a boolean there (so the
  diff list is read from user messages only). *Order:* the upstream `page()` queries `ORDER BY time_created DESC, id DESC`
  with `limit+1`, then reverses, so a page is **oldest-first within the page** and its returned cursor is the **oldest row of
  the page**, to be passed as `before` for the next older page; parts of a message are ordered by part id. **UNVERIFIED:** the
  route handler was not fetched, so that `GET /session/:id/message` returns exactly `page()`'s order, that it sets
  `X-Next-Cursor` (the Bridge's `HistoryPage` reads that header), the default `limit`, and whether the generated SDK's
  `before` query exists at this tag (the OpenAPI document lists it). The Bridge keeps depending only on "chronological within
  a page, `before` continues toward older messages" (the stated MCP server instruction), and locates every anchor by ID.
- **UNVERIFIED:** the response shape of OpenCode `parts` (tool part fields, text part fields). ADR-023 recorded only
  `info.summary`; slice 3 step 0 must record the shapes from the pinned upstream source and fixture them before the
  merge code is written. The routes of this section are those of the ADR-023 pin (`148842ef`, verified against ADR-023
  and `internal/adapters/opencode/diff.go`); the **current** public OpenCode docs show `/api/...` routes with
  `from`/`to`/`context` diff parameters and no `?messageID=`, a different version, so the deployed server's shape is
  UNVERIFIED until step 0 runs against it. The redaction note "a secret split across two parts or messages is not
  caught" stays on the page (DASHBOARD.md already says redaction is a convenience). The Claude items depend on ADR-021's history store gaining a read-only query (ADR-023 section
  1.4); until then the Claude timeline shows items 1, 6 and 7 and an explicit "history pending (ADR-021)" row.

## 5. "Open in VS Code" and the terminal

- **Deep link.** `https://code.nevzatcirak.com/?folder=<root>`, built **only** from a session's admitted root
  (`Session.Root` returned by `Sessions()`), percent-encoded, with no input from the request. The builder takes
  `(admittedRoots []string, root string)` and returns `ok=false` for a root that is not byte-equal to an admitted one,
  a relative path, a path with `..`, a NUL, a control character or a `?`/`#` that would survive encoding. The code
  host comes from `console.code_url` (https only, host must be in `console.code_hosts`). code-server's documented
  folder resolution order is the `workspace` query, then `folder`, then the command line, then the last opened
  workspace or directory (FAQ, read 2026-12-01); the link always supplies `folder`.
  **The link is a convenience, not a confinement:** code-server can open any folder the `cirak` user can read.
- **code-server as a `cirak` user service, private address, TLS.** `--bind-addr <private ip>:<port>`, `--cert`
  and `--cert-key` (documented), user unit with `loginctl enable-linger` (UNVERIFIED for code-server; the pages
  document `systemctl --user enable --now code-server.socket` for socket activation and
  `code-server@$USER` for system units), `--disable-telemetry` and `--disable-file-downloads` (documented).
  `--disable-update-check`, `--disable-file-uploads` and `--disable-workspace-trust` were **not found** in the
  documentation I read, and `--extensions-dir` appears only in a commented OpenRC example of the install page; do not put
  any of them in a unit without checking `code-server --help` on the deployed version. **Workspace Trust** (review #699):
  the link opens agent-touched and third-party content in an editor with a terminal, and VS Code's Workspace Trust is
  what restricts tasks, workspace terminal profiles and extensions in an untrusted folder; do **not** disable it and do
  **not** pre-trust the roots, and verify the deployed version's support and default before enabling the link
  (UNVERIFIED in the documentation read).
- **Recommendation: forward-auth AND code-server's own password (second factor); do not run `--auth none`.** A
  code-server session is an editor and an **integrated terminal as the user that runs it** (the documentation I read
  does not state this; it is how the product works and is UNVERIFIED in the docs): that user is the `cirak` user, whose
  home holds the Bridge token file, the OpenCode password, the TLS key and the CLI login. A forward-auth failure,
  an oauth2-proxy bypass or a Traefik misrouting would otherwise be a root-equivalent-for-Cirak shell. The code-server
  documentation says "Never expose code-server directly to the internet without some form of authentication and
  encryption" and that it rate-limits password attempts to two per minute plus twelve per hour. The second factor is a
  `hashed-password` in code-server's own config (`~/.config/code-server/config.yaml`), set by the maintainer, never
  by a worker or a script in the repository. The cost is a second login in the browser; the benefit is that the
  residual risk of `--auth none` ("any request that reaches the private port with a valid Host gets a shell") does not
  exist. If `--auth none` were ever chosen (D44 Q2 decided against it), the stated residual is: the private port is protected
  only by the firewall instance `code` and Traefik's forward-auth, and any local process of any user that can reach the
  private address gets the `cirak` user's shell.
- **Separate cookie scope.** One oauth2-proxy instance **per host** with a host-only cookie
  (`console.nevzatcirak.com`, `code.nevzatcirak.com`), not one cookie for `.nevzatcirak.com`: code-server renders
  extension webviews, and a domain cookie would be reachable by a compromise of that host (the oauth2-proxy cookie is `HttpOnly` and `Secure` by
  default, DOCUMENTED on the overview page; the prepared change should still name `--cookie-name=__Host-...`,
  `--cookie-samesite=lax`, `--cookie-httponly=true` and `--cookie-secure=true` explicitly, because a `__Host-` name defeats
  cookie tossing from a sibling `.nevzatcirak.com` application). `cirak.nevzatcirak.com/mcp` gets **no**
  forward-auth: it keeps its bearer token (ADR-019) and is not part of this change.
- **Terminal commands, shown on the session page as text to copy (no button executes anything).** Each line is
  generated **only** from a session ID that passes its strict pattern (a lower-case UUID for Claude Code,
  `ses_[A-Za-z0-9]+` for OpenCode), never from a native title or path, and is omitted otherwise (S5 tests it):
  - OpenCode: `opencode attach http://127.0.0.1:4196`: **UNVERIFIED**. The port `4196` is the maintainer's; the
    `attach` subcommand and its argument form are from memory of the OpenCode CLI and were **not** checked against
    the pinned version (`148842ef`, ADR-023 section 1.2) or a running instance.
  - Claude Code: `claude --resume <session-id>`: **VERIFIED in the official sessions documentation** ("You can run
    `claude --resume <session-id>` from any directory", read 2026-11-30; lookup searches the current project and its
    git worktrees first). What is **not** verified is the behaviour when Cirak is running a prompt in the same session
    at the same time: ADR-021 D14 Q1 accepts the residual risk and tells operators not to resume concurrently; the
    page shows that sentence next to the command.

## 6. Invariants (a slice that breaks one is refused)

1. The dashboard keeps no non-loopback listener and no new route that mutates; the `Source` interface stays read-only. **(Amended by ADR-033 S5: the gate is no longer "GET/HEAD only": it also proxies exactly two `POST` templates, and only to the Bridge's dedicated projects socket; the dashboard still gains no route that mutates.)**
2. Without the secret header **or** without an allowlisted identity pair, the gate answers `403` and makes **no**
   upstream call (a test counts upstream calls).
3. The gate's own listener refuses to start without TLS, a host list, a secret file and an identity allowlist of exactly one entry.
4. No secret value (gate secret, token, password) appears in argv, environment, config files in the repository, logs,
   audit lines, pages or test output; the secret file is read once at start and compared in constant time.
5. No path is built from a request: the deep link and every native `directory` value come from the admitted session.
6. The gate's journal lines carry the operator, the route template, the outcome and (allowed requests only) a session id; **never** content, query values or headers. **(Amended by ADR-033 S5: the two write templates, `/projects` and `/projects/{name}/onboard`, are journalled as route templates with the same fields; the write audit lines `project_register` and `project_onboard` add only the validated project name and a closed error code.)**
7. No Lokman code; D28 applies (token values only); no change to the two-user Claude mode or the MCP tool contract.

**Amendment (ADR-033 S5, #1118; applies from the day S5 merges).** ADR-031 invariant 1 and the gate's "GET/HEAD only" rule read: **GET/HEAD, plus the two `POST` templates
`/projects` and `/projects/{name}/onboard`, and nothing else.** The gate proxies them **only** to the projects socket (`console.projects_socket`, a second `0700` Unix socket
that the Bridge serves and that exposes only the projects service); the dashboard socket stays read-only and the admin socket is never reached. A write surface exists only when
that key is set. On a `POST` the gate applies, after the Host, secret and identity checks of this ADR and in this order: the `Origin` is **required** and exactly
`https://<console host>`; the custom header `X-Cirak-Console-Action: 1` exactly once; `Sec-Fetch-Site: same-origin` when the browser sends it; no query string; `Content-Type:
application/json` exactly; a body of at most 4 KiB; a body decoded strictly (no unknown or duplicate field). Every refusal makes **zero** calls to either socket. The upstream request
is built from the matched template and the validated fields; no client header and no other client byte reaches the socket. The invariants 2 to 5 and 7 are unchanged.

**Amendment (D85 item 4, task #1311).** The write surface gains a **third** `POST` template, `/workers/{name}/extensions/approve` (worker name `[a-z0-9]{1,8}`), proxied **only** to a third `0700` Unix socket, `console.extensions_socket`, which the Bridge serves and which exposes only that one template; the projects socket and the dashboard socket never carry it, and a template whose socket is not configured does not exist (a POST to it is refused as before). Every check of the S5 amendment applies unchanged (Host, secret, identity pair, exact `Origin`, `X-Cirak-Console-Action: 1`, `Sec-Fetch-Site`, no query, `application/json`, 4 KiB); the body is exactly `{"digest":"<64 lower-case hex>"}`, decoded strictly (no unknown or duplicate field) and re-encoded by the gate. The gate has no session store and no CSRF token: "the console gate session" of D85 means the secret plus the identity pair of this ADR, and the replay and stale guard is the digest the Bridge re-checks. The dashboard gains one read route, the prefix `/workers/` with the single page `GET /workers/{name}/extensions`, and one script, `/dashboard-extensions.js`; the dashboard itself still refuses every method but `GET` and `HEAD`.

**Amendment (D91, task #1448).** The write surface gains a **fourth** `POST` template, `/workers/add`, proxied **only** to a fourth `0700` Unix socket, `console.workers_socket`, which the Bridge serves and which exposes only that one template; the projects, extensions and dashboard sockets never carry it, and a template whose socket is not configured does not exist. Every check of the S5 amendment applies unchanged (Host, secret, identity pair, exact `Origin`, `X-Cirak-Console-Action: 1`, `Sec-Fetch-Site`, no query, `application/json`, 4 KiB). The body is exactly `{"name","repo"}` and optionally `"gh_from"`, three strings of closed shapes (a worker name `[a-z0-9]{1,8}`, a GitHub `owner/repo` with no `.`, `..` or `.git` repository, a second worker name that is not the first), decoded token by token (no unknown or duplicate key, no backslash, nothing after the object) and re-encoded by the gate in a fixed order. The gate's audit line carries the worker name and never the repository or the login source. The read allowlist gains `GET /workers/add` and `GET /workers/add/{name}` (the page and the state of one add), served by the read-only dashboard with the script `/dashboard-extensions.js`, which the extension page already loads; the dashboard still refuses every method but `GET` and `HEAD`. See ADR-040 section 12 for the Bridge's half: the same-user refusal, the background flow, the restart and the rollback.

**Amendment (ADR-038 A2 HP1, task #1472).** The write surface gains **two more** `POST` templates (the fifth and the sixth), `/profiles/{name}` (profile name `[a-z0-9-]{1,32}`: the non-secret fields) and `/profiles/{name}/secrets/{secret}` (secret name `[a-z0-9_]{1,32}`: set, replace or delete one secret), proxied **only** to a **fifth** `0700` Unix socket (after the projects, extensions, dashboard and D91 workers sockets), `console.profiles_socket` (DESIGN-QUESTION 5 of ADR-038 A2 is assumed answered "a socket of its own", its recommendation; if the maintainer answers "shared", this amendment changes with it); the projects, extensions, workers and dashboard sockets never carry them, and a template whose socket is not configured does not exist. Every check of the S5 amendment applies unchanged (Host, secret, identity pair, exact `Origin`, `X-Cirak-Console-Action: 1`, `Sec-Fetch-Site`, no query, `application/json`, 4 KiB). The bodies are exactly `{"version":N,"description","model","git_name","git_email"}` and `{"action":"set|replace|delete","value","expires":"YYYY-MM-DD"}` (a delete carries neither value nor expiry), decoded strictly (the closed key set byte for byte, no duplicate key, nothing after the object) and **re-encoded by the gate**. **A secret value passes through the gate once, in that body to the Bridge, and is in no gate record:** the audit line (`profile_fields` or `profile_secret`) names the operator, the profile, the secret name and the closed action and nothing of the body; the journal names the template only; and the **answer is rebuilt from its closed fields** (`version` and an 8-hex `fingerprint`, or `error_code` and `reason`), so nothing else the socket says reaches the browser. The dashboard gains one read route pair (`GET /profiles` and the prefix `/profiles/` with the page `GET /profiles/{name}`) and no script: the pages are read-only in this build (the form script would break the D34 sum; DESIGN-QUESTION 1 of ADR-038 A2 section 10), so no dashboard script POSTs to the profile templates yet. The proxy in front of the gate terminates TLS and sees the request body: it **must not log bodies** (`docs/deploy/CONSOLE.md`, "Prepared change": no `$request_body` in an nginx `log_format`, no body logging or debug mode in oauth2-proxy or Traefik, no WAF or tracing capture of `POST /profiles/*`). The deny list of a single_user Claude worker names this socket's directory and `<workspace.state_dir>/profiles` (task #1487); the residual is in ADR-038 A2 section 10, DESIGN-QUESTION 2. The Bridge refuses every change while a harness runs as its own user (ADR-040 3.1, the rule of the extensions socket), and does not open the socket then.
**Amendment (ADR-038 A2 HP4, task #1511).** The write surface gains **one more** `POST` template (the seventh), `/profiles/{name}/opencode`: set or clear a profile's OpenCode body. It is proxied **only** to `console.profiles_socket` (no new socket) and every S5 check applies unchanged (same-origin, the custom header, content type, identity pair, no query, the strict body). **What differs:** the body is `{"version":N,"body":{...}}` or `{"version":N,"body":null}` and the gate's bound for this one template is **20 KiB** (the closed schema allows 16 KiB of body; every other template keeps 4 KiB, both pinned); the gate decodes the body with the closed schema of `internal/ocrender` through `profiles.DecodeOpenCode` (a key outside the list, a **literal** key where a reference is required, a duplicate key, anything after the object is a `400` at the gate, and the refusal and the audit never hold the body) and **re-encodes it canonically**, so the Bridge receives only the validated fields in a fixed order; the answer is rebuilt from the same closed fields as the other two profile templates. **The body holds references to secrets of the profile, never a value**: the gate's request, response, journal, audit and log can therefore not hold a key by this route, and the renderer that inlines a key into `opencode.json` (`ocrender.Render`) is imported by no package of the console, dashboard or MCP (pinned). The audit event is `profile_opencode` with the profile and the action `opencode` or `opencode_clear`. The Bridge answers `409` for a stale version and `400` with the reason `no_such_secret` for a reference to a secret the profile does not hold. **No browser form** ships with it: a form needs a page script, which is DESIGN-QUESTION 1 of ADR-038 A2 section 10 (D34); the page shows the canonical body read-only. `TestOnlySevenPostTemplatesExist` pins the exact set.

**Amendment (task #1529, D94).** The profile pages now carry the forms and their script, `dashboard-profiles.js` (D94 raised the D34 sum to 40 KiB). **No template, route or socket is added:** the forms POST to the same two templates through the same gate checks. One change of a body: the fields body accepts `"version":0`, which means **create** (the store's existing rule: a profile that exists answers `409 stale`, so a create never overwrites), so a named profile can be made from the console. A secret value is typed into a `type="password"` field that the page never fills, is cleared by the script before the request is sent, and travels only in the request body. A deployment the Bridge refuses (same user, owner unknown) shows the forms disabled with the reason and loads no script. The OpenCode body editor of HP4 waits for PR #1517's route. **Task #1545:** the same script also posts the OpenCode body to the HP4 template `/profiles/{name}/opencode` (an editor on the profile page); no template, route or socket is added and the gate's refusals still carry the status text only.

**Amendment (ADR-038 A4 CN1, task #1623, D100 item 3).** ADR-038 A4 section 3.4 adds the **four** templates of a connect, and D100 answers that they share the profiles socket: `POST /profiles/{name}/connect/{account}` (start), `POST /profiles/{name}/connect/{account}/code` (send the pasted code), `POST /profiles/{name}/connect/{account}/cancel`, and `GET /profiles/{name}/connect/{account}` (the state word, the link when the helper printed one, the seconds left; never a value), where `{account}` is one of `claude`, `claude_login`, `github`. They are proxied **only** to `console.profiles_socket` (no new socket: a connect writes only the profile's own secrets, the same surface as the secret form, and the same same-user rule is asked) and every check of the S5 amendment applies unchanged (Host, secret, identity pair, exact `Origin`, `X-Cirak-Console-Action: 1`, `Sec-Fetch-Site`, no query, `application/json`, 4 KiB, same-origin); the answer is rebuilt from closed fields, and the audit line names the operator, the profile, the account and the closed word, never a link, a code or a token. **CN1 only records them: they are refused by the gate until a handler exists** (a request for one is a `404` that reaches no socket; `WriteTemplates` had seven at CN1; the dashboard's read allowlist has no such route), and CN3 (Claude) and CN5 (GitHub) add each template together with its handler, its audit event and the change of this paragraph.

**Amendment (ADR-038 A4 CN5, task #1625).** CN5 builds **two** of the four connect templates, for the one account `github` (the Bridge's own device flow, `internal/githubflow`): `POST /profiles/{name}/connect/github` (start) and `POST /profiles/{name}/connect/github/cancel`, both on `console.profiles_socket` with every check above and the profile name from the path. The body is exactly `{}` (the gate re-encodes it as `{}`; any key, duplicate or trailing data is a `400` before a socket), so a request names no link, no code, no client id and no scope; `console.github_client_id` is read by the Bridge, not by the gate, and is public. The audit line has the action `connect_github` or `connect_cancel`, the operator and the profile, never a link, a code, a client id or a token; the answer is rebuilt from its closed fields as every profile answer is. `WriteTemplates` has nine. `claude`, `claude_login`, the code route and the `GET` stay refused by the gate (a `404` that reaches no socket) until CN3, CN4 and a later read slice add each with its handler: the card reads its state from the Bridge's own model and reloads, so no read route is needed yet.

**Amendment (ADR-038 A6 TF1c, task #1813).** The write surface gains **two more** `POST` templates (the tenth and the eleventh), `/workspaces/{id}/start` and `/workspaces/{id}/stop` (the ID in its closed shape `ws_` and 26 characters of `a-z2-7`), proxied **only** to a **sixth** `0700` Unix socket (after the projects, extensions, dashboard, D91 workers and profiles sockets), `console.workspaces_socket`; no other socket carries them, and a template whose socket is not configured does not exist. There is **no create, no delete and no wake** template: those are later slices (ADR-038 A6 section 8) and each needs its own review. Every check of the S5 amendment applies unchanged (Host, secret, identity pair, exact `Origin`, `X-Cirak-Console-Action: 1`, `Sec-Fetch-Site`, no query, `application/json`, 4 KiB). The body is exactly `{}` (the strict decoder of the connect templates: no field, no duplicate key, nothing after the object), re-encoded by the gate as `{}`; the workspace is in the path and **nothing a client sends is read**. The upstream path is built from the matched closed shape, never copied. The **answer is rebuilt from its closed fields**: `{}` for a success, and for a refusal only `error_code` and `reason` when each has its closed shape, so a path, a container, a daemon text or a token the socket might say never reaches the browser. The audit line (events `workspace_start` and `workspace_stop`) names the operator, the workspace ID, the closed action and the outcome and reason, never a path, a body or a value; the journal names the template only. The gate's bound for one action is **4 minutes**, longer than the Bridge's own for a start (3 minutes, the health wait inside it). The proxy in front of the gate terminates TLS and **must not log bodies** (as for the other write sockets). The Bridge refuses every action while a harness runs as its own user (ADR-040 3.1, the rule of the profiles socket), does not open the socket then, and the directory of the socket is in the deny list of a single_user Claude worker. `TestOnlyElevenPostTemplatesExist` pins the exact set. **Two independent security reviews with mutants** are the condition of the merge (ADR-038 A6 section 8: without them TF1c does not ship). No browser script POSTs to these templates yet (TF1d).

**Amendment (ADR-038 A12 section 4, WS-CLEAN-2, task #1956).** The write surface gains **one more** `POST` template, the **twelfth**, `/workspaces/{id}/clear-cache`, on the same `console.workspaces_socket` with every check of the TF1c amendment (the closed ID, the strict `{}` body re-encoded by the gate, no query, the S5 headers, the owner gate and the same-user refusal on the Bridge's side). It empties the download cache of one **stopped** workspace through `wslife.Manager.ClearCache` (the workspace's lock, the `clear_cache` transition lines; a running workspace is refused `workspace_busy`). The audit line's event is `workspace_clear_cache` and its action `clear_cache`; the answer is rebuilt from its closed fields as for start and stop. `WriteTemplates` has twelve. The page of a stopped workspace shows the size of its downloads and loads `dashboard-workspaces.js` (its own 4 KiB cap, D112) only when the button is shown; the button asks the person to confirm first. There is still no create, delete or wake template.

**Amendment (ADR-038 A6, STOP-BTN, task #2123).** The write surface gains **one more** `POST` template, the **fourteenth**, `/workspaces/{id}/stop-anyway`, on the same `console.workspaces_socket` with every check of the TF1c amendment (the closed ID, the strict `{}` body re-encoded by the gate, no query, the S5 headers, the owner gate and the same-user refusal on the Bridge's side). It is the stop of a workspace that the plain stop refused (`workspace_busy`) only because of what is not the Bridge's own: through `wslife.Manager.StopAnyway`, which **never stops a run of the Bridge's own** (an execution running, submitting, waiting for approval or of unknown end, a held guard; `workspace_in_use`). The page asks twice (Stop, then Stop anyway). The audit line's event is `workspace_stop_anyway` and its action `stop_anyway`. No delete, create or wake template exists.

**Amendment (ADR-022 A3, PUB-3, task #2169).** The write surface gains **four more** `POST` templates, the **sixteenth to nineteenth**, all on `console.projects_socket` (never a new socket, never the profiles socket: the publishing token is **not** a profile secret and never the profile's login) and with every check of the S5 amendment (Host, the shared secret, the identity pair, the exact `Origin`, `X-Cirak-Console-Action: 1`, `Sec-Fetch-Site`, no query, `application/json`, at most 4 KiB, a strictly decoded body re-encoded by the gate): `/publish/token` (the write-only form of the publishing token: `{"action":"set","value":"…","expires":"YYYY-MM-DD"}` or `{"action":"clear"}`), `/publish/switch` (the operator's key, `{"on":bool}` and, switching on, the two statements of D156 `one_repository` and `main_ruleset`) `/projects/{name}/publish` (one project's switch, `{"on":bool}` and, switching on, `public_ok`) and `/projects/{name}/publish/forget` ("Forget this branch": `{"workspace":"…","agent":"…"}`, the Bridge stops calling a branch it made its own; **the branch on GitHub is not touched**). **The token's value passes through the gate once and is in no audit line, no journal line and no answer: the gate rebuilds the answer of every publishing template** (`{}` for a success, only the closed `error_code` and `reason` for a refusal). The audit events are `publish_token`, `publish_switch`, `project_publish` and `project_publish_forget`, the closed action `set`, `clear`, `on`, `off` or `forget`. No template reads a token, lists a repository or reaches GitHub; the Bridge's store (ADR-022 A3 section 14) does the rest. A process without publishing answers `FORBIDDEN publish_disabled` on the socket.

**Amendment (ADR-022 A2 section 6, AGENT-ARCHIVE, task #2264).** The write surface gains **one more** `POST` template, the **twenty-seventh** (LOGIN-L2b-3's `/login/settings` is the twenty-sixth), `/workspaces/{id}/agents/{agent}/archive`, on the same `console.workspaces_socket` with every check of the TF1c amendment (the closed ID, no query, the S5 headers, the owner gate and the same-user refusal on the Bridge's side) and an agent's name of the closed shape (ADR-022 A2 2.1). Its body is, as the removal's (D145), exactly `{"confirm":"<the agent's name>"}`, re-encoded by the gate and checked again by the Bridge: the person types the agent's name. It archives **one agent** of a **stopped** workspace through `wslife.Manager.ArchiveAgent` (the agent's export, verified and with no stash, its sessions archived, the tree compared with the export again, its directory removed; ADR-022 A2 6, FIX-2270) with the removal's bound; the workspace and its other agents are untouched. The audit line's event is `workspace_archive_agent`, its action `archive_agent`; the Bridge's line names the agent. `WriteTemplates` has twenty-six. The page has no button for it yet (a follow-up): the template is reachable only by a client of the gate that sends the S5 headers.

**Amendment (ARCHIVE-PAGES, task #2722, D213).** The gate reads three more pages, each a row of the access table's `see: state` like the project and agent pages: `/projects/{name}/cleanup` (G-Cleanup), `/projects/{name}/archived` (G-Archived) and `/projects/{name}/{workspace}/{agent}/archive` (G-Archive), each part in its closed shape and a workspace of a write word refused as for the agent page. The archive's `POST` is unchanged; what changed is the page in front of it: **nothing is typed** (D213: the page is the second yes). The archive page's script sends `{"confirm":"<agent>"}` for each row the person archives, one after another; a refusal says its reason beside the agent's name and the next goes on. The project page no longer holds the typed archive. G-Archived lists the agents whose export (`<artifact_dir>/<id>/<stamp>/` holding `<agent>.refs`) belongs to a workspace record of the project, with its date and size; it has no download until ARCHIVE-DOWNLOAD.

**Amendment (FIX-2847, task #2863, D235).** Nothing changes at the gate. The pages themselves: G-Cleanup has a box for each agent it can archive, ticked when the agent's work is saved (it
changed nothing, or every change is committed and on GitHub) and not ticked when it is not, or not known; the page's script archives exactly the ticked rows, and its button counts them.
G-Archive says the agent's work ("Its work") before the yes; until WORK-STATE (#2809) reaches the console's source the work is "not known". A person whose access table does not let them make
the archive write (`/workspaces/{id}/agents/{agent}/archive`) sees no button and no box and is told so; the dashboard asks `access.WriteAllowed` with the person the handler decided (ADR-044
P1), and the gate and the Bridge still check the write itself.

**Amendment (ADR-041 G0, D86 item 1, task #1313; the gate side of the console transcript view).** The gate's read allowlist gains, and nothing else changes:

- **Two session sub-paths** under the existing `/session/` prefix, matched by `matchSessionPath`: `GET /session/{harness}/{id}/transcript` (journal template
  `/session/{harness}/{id}/transcript`) and `GET /session/{harness}/{id}/transcript/output/{item}/{part}` (journal template with those two placeholders), where `{item}` is
  exactly `<execution_id>:<seq>`: the execution id in the shape of `validItem`'s first half (`[A-Za-z0-9][A-Za-z0-9_-]{0,127}`), one colon, then one to nine decimal digits
  (`validTranscriptItem`; a doubled colon, a dot, so `..`, or any other byte is refused, and `cleanPath` already refuses every percent escape), and `{part}` is the one fixed word
  `input` or `output`. `{harness}` and `{id}` are checked as on every session route (`knownHarness`, `idPattern`). The upstream path is rebuilt from the validated segments; the
  item is **resolved by the Bridge from its own store, never from a path in the request** (invariant 5). The journal names the template and the session only, never the item,
  the part or a query value (invariant 6).
- **A transcript `queryPolicy`** read on the transcript page only (not on its per-item route, not on any other route): `view` in the closed word set `all`, `conversation`,
  `tools`, `problems`; `run` of one to three decimal digits; `q` decoded once, then at most **64 bytes** (the bound of the sessions search field) of `[A-Za-z0-9 ._:/-]` and
  forwarded re-encoded in its canonical form (`url.QueryEscape`). Anything else (markup, a quote, a percent sign, a control or non-ASCII byte, an empty or over-long value) is
  dropped, and the page then renders **unfiltered**. As in `cleanQuery` for every route, the **first occurrence of a key decides** and every other pair is dropped, never
  forwarded and never an error; `archived=1` keeps its existing rule.
- **The transcript script** `/dashboard-transcript.js` is an exact route of the gate, **named ahead of the dashboard** (`aheadRoutes`; ADR-041 invariant 9): the route-table test
  requires the gate's exact routes to be the dashboard's plus that list, and fails once the dashboard serves a listed route (it must then leave the list). It is pinned literally
  in `TestGateExactRoutesArePinned`.

Until ADR-041 T1 (page and per-item route) and T5 (script) merge, the dashboard serves none of the three and they answer **404** through the gate (a test drives the real
dashboard handler). The method set, the Host, secret, identity and budget checks, the two `POST` templates of the ADR-033 S5 amendment and invariants 1 to 7 are unchanged.

## 7. Deployment split

| Where | What |
| --- | --- |
| **cirak (this repository, slices of section 8)** | `cirak console serve` (gate), its config keys (`console.listen`, `console.tls_cert`, `console.tls_key`, `console.socket`, `console.hosts`, `console.gate_secret_file`, `console.allowed_identities`, `console.signout_url`, `console.code_url`, `console.code_hosts`; env `CIRAK_CONSOLE_*`, secrets only by file), the timeline routes and `Source.SessionTimeline`, the deep-link builder, the gate's audit journal line, `prompt_bytes` and the ring `seq`, `docs/deploy/CONSOLE.md` (operator setup, acceptance checklist), `cirak doctor` checks for the new keys. The names are **proposals** until slice 1. |
| **Preconditions outside Cirak** | The maintainer's GitHub account has **MFA** enabled (D43): it is a GitHub account setting, Cirak cannot enforce or check it; the sign-in is the only door to the forward-auth session. |
| **ix-deployment (prepared by the desk; workers never touch it or the host)** | oauth2-proxy stacks (one per host, host-only cookies named `__Host-...`, `--cookie-samesite=lax`, `--cookie-httponly=true`, `--cookie-secure=true`, the identity headers by `--set-xauthrequest` or, with the alpha configuration, by `injectResponseHeaders`, `--reverse-proxy` with `--trusted-proxy-ip` set, `--authenticated-emails-file` with one email, no `--trusted-ip`, no `--pass-access-token`); the Traefik routers `console` and `code` with one shared middleware chain `forwardAuth` (with `authResponseHeaders` listing the identity headers and, preferred, the gate secret header) -> or the fallback `headers` (secret) (`trustForwardHeader`, entry-point `trustedIPs` and `aliasHeadersStrategy`, `maxResponseBodySize`, `tls.insecureSkipVerify: false`, the Traefik API and dashboard not exposing dynamic configuration); firewall instances `console` and `code` in `hb-firewall`; the code-server user unit template, certificate and the maintainer-set password; the user unit for `cirak console serve` and its `0600` secret file; DNS for the two hosts. |
| **Acceptance checklist (the desk runs it; record the exact status per case, never guess)** | (1) no session cookie on the console host -> **`401`** from the auth endpoint through forwardAuth (or a `302` to the sign-in only if the deployment added an error-redirect; the desk records which), and **no upstream call**; (2) forged `X-Auth-Request-*` pair with no session cookie, on **every** router that carries the secret -> the same status as (1), never `200`; (3) valid session, identity not on the allowlist -> **`403`** and one `outcome=refused reason=identity` journal line; (4) request straight to the private port without the secret header -> **`403`**, zero upstream calls; (5) `Origin: https://evil.example` -> **`403`**; absent `Origin` on `GET` -> **`200`**; `Origin: null` -> **`403`**; (6) `POST`, `PUT`, `DELETE` -> **`405`**; a path outside the allowlist -> **`404`**; a `GET` with a body -> **`400`**; (7) code-server WebSocket works through Traefik with the Host unchanged; (8) `/mcp` still works with its bearer and has no forward-auth; (9) the gate secret appears on **no** router without forwardAuth and in **no client response** (the preferred delivery, with an auth-only oauth2-proxy), or the forged-identity test of (2) fails closed (the fallback); (10) the `401` or `302` that an **unauthenticated** request receives carries **no** gate-secret header. |

## 8. Slices (at most five; one PR each; RED-first tests; mutants)

Each slice first writes its tests and watches them fail for the right reason (a stub that compiles and returns the
wrong answer), then the code. Mutants are applied to a sandbox copy, must compile, and each must be killed by a named
test; a survivor adds a test. `GOOS=darwin go build ./...` and `go vet` stay green (the gate is not Linux-only).

1. **S1 gate** (`cmd/cirak console serve`, `internal/console/gate.go`): the three gates, header stripping, the path
   and method allowlist, the proxy to the socket, TLS-only start.
   Tests: no secret, empty secret, wrong secret -> `403` and **zero upstream calls** each; correct secret with no
   identity, with only one of the two identity headers, with an empty one, with a duplicate or case-variant identity
   header -> `403` and **zero upstream calls** each; `POST` -> `405`; a body (`Content-Length` above 0,
   `Transfer-Encoding`, `Expect`, **an HTTP/2 `GET` with DATA frames and no `content-length`**) on a `GET` -> `400` upstream-free; a path outside the list -> `404` upstream-free, and
   the path cases `//`, `/./`, `%2f`, `%2e`, `%5c`, `%25`, `;`, `%00`, backslash and an absolute-form target -> `404`; **Origin: absent on `GET`/`HEAD` allowed, the
   same origin `https://<host>` allowed, a foreign origin, `null`, `http://<host>`, `https://<host>:8443` and a
   second `Origin` header each `403`**; `Host` with a port, a trailing dot or a duplicate -> `403`, **an upper-case `Host` equal to an entry after lower-casing -> accepted**; a spoofed
   `X-Cirak-Operator`, `Cookie`, `Authorization`, `Proxy-Authorization`, `X-Real-IP`, `X-Original-URL` are not forwarded,
   and a hostile `Connection: X-Cirak-Operator` does not delete the gate's own header (the proxy uses `Rewrite`); start
   refused without TLS, secret file, hosts or allowlist; secret file with a mode wider than `0600`, a symlink, a foreign owner, or a group/other-writable parent directory **or ancestor** refused; the rate budget keys on the TCP peer.
   Mutants: skip the secret compare; compare with `==` instead of constant time (flagged by a timing-shape test or
   `subtle` use check); check identity before the secret; let one empty header pass; forward `Cookie`; accept `POST`;
   skip the Origin check; treat an absent `Origin` as refused; accept `null`; default hosts to `*`; use `Director`
   instead of `Rewrite`; open the secret file without `O_NOFOLLOW`; test only `Content-Length` for the body; reject an
   upper-case `Host`.
2. **S2 identity and audit** (`internal/console/identity.go`, the gate's journal line): the pair match, the
   allowlist, the audit line, the top-bar identity.
   Tests: allowlisted user with the wrong email, wrong user with the right email, case and Unicode look-alikes
   (`user` compared byte-exact after trim, never case-folded), an empty allowlist or more than one entry refused at
   start; the journal line has the operator and the **route template** and contains none of the query, header or body
   bytes (golden test with a hostile query string); a refused request logs the reason and **no session id**, an allowed
   session route logs its session id; the dashboard renders `X-Cirak-Operator` escaped in the top bar and renders
   nothing when it is absent.
   Mutants: match user only; match email only; case-fold the user; log the raw URL; log a header value; log a session id
   on a refusal; render the operator unescaped.
3. **S3 timeline data** (`internal/dashboard` `Source.SessionTimeline`, `timeline_merge.go`, the OpenCode and Claude
   readers, the ring `seq` and generation token, the manager's execution insertion index (a requirement) and the
   `prompt_bytes` attribute in `internal/mcp/audit.go`): step 0 records the OpenCode `parts` and `info.summary.diffs`
   shapes and that the native list is chronological, from the pinned source, into the ADR section 4 note and fixtures;
   the heads merge; the position cursor with `hw`; per-source failure.
   Tests: golden merge of the three item sources with equal timestamps (rank rule); **every item of every source has a unique
   `pos` (a fixture with a message that has many parts and several diff files, several executions, one of each real state, each with its liveness and permission blocks nested)**; per-source order under a hostile clock (a later item with an earlier time keeps its `pos`
   place, and a clock that steps back between pages changes nothing); the ring assigns a monotonic `seq` at append and
   the entry carries it, and `seq` is a decimal string in the JSON; **append between pages: after page 1, append items
   to every source, including a source that had emitted nothing on page 1, and add a new part to an already-emitted
   message and a new diff file to an old turn: page 2 returns exactly the items below the anchors and at or below
   `hw`, with no duplicate, no gap, none of the new items (a new audit entry, message or execution) and no re-emission of the changed
   message; an older execution whose state changed is not a new item; a refreshed page 1
   shows them**; cursor round trip across several pages with no duplicate and no gap, `before` exclusive, and the
   concatenation of the pages equal to one full merge of the same fixture; **a page boundary inside a message with many
   parts and inside a turn with many diff files (the item is atomic and capped: the page ends before an item that would
   exceed 512 KiB, a single oversized item is truncated by its own caps, and the cursor still advances)**; **executions: one item per execution with
   `pos` = its insertion index; every real state (`submitting`, `running`, `waiting_for_permission`, `unknown`,
   `completed`, `failed`, `interrupted`) is shown as read, a repeated `waiting_for_permission` or `running` and an
   `unknown` later promoted to a terminal state change the item's content but never its `pos` or the item count; an
   execution created after page 1 is above `hw` and not on page 2; a state change on an older execution creates no
   new item; an execution whose first observation is mid-stream (after a restart nothing is replayed: the generation
   token expires the cursor) gets the next insertion index**; **a source that was empty at page 1 has `hw: null` and
   emits nothing on later pages, and a cursor without `hw` is `400`**; **the working-tree diff appears only in the first-page
   header, never on a later page and never as a cursor anchor**; **native paging: a session with more than 200 messages
   and a fake whose full list would exceed 8 MiB is served through `HistoryPage` windows, a window over 8 MiB is retried
   with 100, 50 and 25 and then reported unavailable for that source only, the anchor is located by ID in
   the re-read window, a window re-read after head appends still finds it, an anchor ID that vanished or sits more
   than 200 messages deep with an empty `h` gives the "history moved" marker and never a duplicate or a skip, and no
   index is stored anywhere in the cursor**; ring rotation between two page requests: the anchor stays valid and the
   source ends with the explicit gap marker, never a silent skip; a restart (a new generation token) between pages: the
   old cursor is `400 cursor_expired`; a page window that starts after a clock regression produces the same order as a
   full read; a malformed or oversized (over 4 KiB) cursor -> `400`; `limit` clamp; one source failing leaves the
   others; at most five native reads per page (counted in the fake); an unlisted session -> `ErrNotFound` before any
   native call; `prompt_submission` carries `prompt_bytes` and still no prompt byte; the method-set test still proves
   read-only.
   Mutants: a cursor that stores a time or an effective time; a prefix-maximum key; an anchor recomputed from a
   window; an inclusive `before`; a cursor as a ring index; **a native anchor stored as a list index**; **a re-read
   without the ID lookup**; **no `hw` capture**; **diffs keyed by the message position alone (non-unique)**; **one item
   per execution state or per marker kind (a non-unique or invented position); a state ordinal instead of the insertion
   index; `hw` absent treated as unbounded; no window shrink on `ErrResponseTooLarge`**; **the working-tree diff emitted as a timeline item or on every page**; **a
   whole-list read per page**; **an item split across pages**; a cursor that ignores the generation token; `seq` encoded
   as a JSON number; a merge that sorts all items by time; swap the rank; drop the gap marker; ignore the `limit`
   clamp; call native before the ACL check; log the prompt text.
4. **S4 timeline page and redaction** (`internal/dashboard` views, assets, the JSON twin): the page, the legend, the
   collapses, the caps.
   Tests: golden HTML and JSON for a fixture with a planted secret in a message, a tool command and a tool output (the
   output stays collapsed; every planted value is replaced in both forms); a pattern split by the 8 KiB cut is still
   redacted (redact-then-truncate); a planted secret in a **tool part title** (a `bash` command line) is redacted and
   collapsed; the per-item expand route applies the same redactor and cap and is in the gate's path allowlist; every text
   is escaped (a `<script>` title); the page has no new script origin and keeps the CSP of A1.6; the "Cirak does not see
   the chat text" note and the "redaction is a convenience" sentence are present.
   Mutants: truncate before redact; skip the redactor for tool output or titles; render a text unescaped; drop the cap.
5. **S5 deep link and docs** (`internal/console/deeplink.go`, `docs/deploy/CONSOLE.md`, `cirak doctor` keys, README and
   CONTRACTS pointers): the builder, the session page link and the terminal commands (as text), the operator runbook,
   the acceptance checklist of section 7.
   Tests: the builder refuses a root that is not admitted, a relative path, `..`, a NUL, a control character, a
   trailing-dot or case variant, an `https` host outside `console.code_hosts`; an admitted root round-trips with
   percent-encoding (spaces, `#`, `?`, non-ASCII); the session page shows the link only for a listed session; the
   terminal command lines are built only from IDs that pass the strict pattern and are omitted otherwise; a docs
   test requires that no sentence claims the OpenCode `attach` form is verified.
   Mutants: skip the admitted-root check; build from the request; skip encoding; accept `..`; accept a code host
   outside the list; build a command line from a title.

### Carried design items and tests (end of section 8; nothing here is decided by the acceptance)

- **#733 P3-2 / #740 P3-2, window shrink and anchor (design item for S3):** a successful shrunk window (limit 100, 50 or
  25) that does not contain the anchor may be a false "history moved". S3 proposes, **as an ADR-031 amendment with its
  own review**, paging down through the smaller window's returned cursor within the read budget, and states which
  window's cursor becomes the next page's `h`; tests (a more than 8 MiB 200-message window whose anchor lies in the older
  half) and a mutant belong to S3. Until that amendment is accepted the section 4 rule above stands as written.
- **S3 test:** the item's own `Updated` time is shown and a later page never presents an earlier state as current.

## 9. Decided (D44, 2026-12-01)

The maintainer answered every question as recommended (issue #117 comment 7320027715). The recommendations below are now
decisions; the text of the other sections is unchanged by the decision.

1. **Gate trust.** The **shared-secret header** gate; mTLS is not used now.
2. **code-server second factor.** code-server **keeps its own password**; `--auth none` is not used.
3. **Identity match.** The GitHub **login and the verified primary email** must both match.
4. **Claude Code in the timeline.** Ship with the "history pending (ADR-021)" row (items 1, 6 and 7 for Claude) and the
   OpenCode view now; do not wait for ADR-021's read-only history query.
5. **code-server's user.** code-server runs as the **`cirak` user** (D43), not a second lower-privilege user.

### Questions and recommendations (unchanged, kept as the rationale)

1. **Gate trust: shared secret header (recommended) or mTLS from Traefik?** Secret is simpler and rotates by replacing
   two files and restarting the gate (a short `403` window while they differ); mTLS (`serversTransport.certificates`, confirmed in Traefik
   v2.11) leaves no secret in a route file but adds a client CA, and has the same "proves the router, not forwardAuth"
   property. The recommended delivery of the secret is **with the auth response** (section 2), which is stronger than
   either. Either way the three checks stay.
2. **code-server second factor: keep its own password (recommended) or `--auth none` behind forward-auth and the
   firewall?** The password costs one more login and removes the "reach the port, get a shell" residual.
3. **Identity match: require the GitHub login **and** the verified primary email (recommended), or the email only?**
   Logins can be renamed and re-registered and the email is verified (an assumption, section 3); requiring both
   narrows both.
4. **Claude Code in the timeline: ship with items 1, 6, 7 and the "history pending (ADR-021)" row (recommended), or wait
   until ADR-021 gains the read-only history query?** Shipping first gives the OpenCode view now.
5. **code-server's user: keep the `cirak` user as decided (recommended by D43), or a second, lower-privilege user that
   can read only the project roots?** The `cirak` user's home holds Cirak's own secrets; a second user needs the
   file-permission work of ADR-021 two-user mode and is the safer, costlier option. No change is proposed here. The
   blast radius of the `cirak` user's shell is that of the single-user Claude mode (ADR-021 A1, PR #684, ACCEPTED D44).

## 10. Alternatives considered

- **Cloudflare Access or a VPN (Tailscale) in front of the dashboard.** Rejected only because D43 chose
  oauth2-proxy + GitHub on the existing Traefik; both remain valid later replacements of the forward-auth hop without
  changing the gate (it only needs an identity pair and the secret).
- **A write-capable console (send prompts, interrupt) in the browser.** Out of scope: ADR-023 D9 keeps all actions in
  Claude Chat through the MCP tools; VS Code and the terminal cover manual intervention.
- **A cookie and login inside Cirak (ADR-023 option (b)).** Rejected again: a second credential and a second auth
  code path inside the process that holds the tokens.

## 11. Limitations and UNVERIFIED

- **No live system was contacted.** No Traefik, oauth2-proxy, code-server, OpenCode, Bridge, dashboard or Claude CLI
  was run; every statement about their behaviour is from documentation read by web fetch on 2026-11-30/12-01 or from
  the repository at `c009d63`. The long pages were truncated and partly summarised by the fetcher; a statement
  that rests only on such a summary is marked here.
- **Closed by review #699 (upstream source and pages):** Traefik v2.11 removes a client-sent copy of every header listed
  in `authResponseHeaders` (source); the oauth2-proxy cookie is `HttpOnly` and `Secure` by default (overview page); the
  GitHub provider takes the email only when verified and primary (source); `injectResponseHeaders` supports a static
  secret value (alpha configuration page) but is incompatible with the legacy `--set-xauthrequest`.
- **UNVERIFIED:** that the preferred delivery (secret with the auth response) works on the real stack (acceptance item 9);
  a Traefik example for `/oauth2/auth` (the endpoint's 202/401 are now documented, section 2); whether oauth2-proxy
  limits the static header to a 202 answer; `--github-user` as the only restriction;
  the OpenCode `parts` shapes and the deployed server's diff routes; the OpenCode `attach` command form; code-server's
  terminal user, `--auth none` semantics and Workspace Trust support and default (no `--auth none` warning on the pages;
  no flag list for `--disable-update-check`, `--disable-file-uploads`, `--disable-workspace-trust`); code-server user-unit
  and linger instructions; the code-server version and release date (not on the pages); that the audit ring's `seq`
  fits the ring's lock discipline and that the manager exposes or can add the execution insertion index (S3
  requirements); that the native list is chronological and that `HistoryPage`'s `before` accepts the cursor it returned
  (S3 step 0; no assumption that message or part IDs sort is made any more); Traefik `addAuthCookiesToResponse` is not in v2.11 and is not used.
- **Sources (all read 2026-11-30 or 2026-12-01):** Traefik v2.11 forwardAuth and headers middleware pages;
  oauth2-proxy overview and GitHub provider pages (docs 7.15.x); code-server guide, FAQ and install pages; Claude Code
  sessions page; the repository files cited in section 1.
- The merge ordering across sources is a presentation rule, not a causal order; the legend says so. Within one source
  the order is exact.
- **Scope of the remote data set (review #712):** the remote timeline shows user prompt text and assistant text (items 2
  and 3) and redacted tool titles, a wider remote data set than the loopback dashboard's diffs and state; the maintainer
  accepted the recommendations (D44), and the redaction, bounds and collapses of section 4 are the mitigation.
- **Declined as not in this ADR:** the conditional post-init `cwd` check and the budget of the pre-`exec` `lstat`
  (review #711 P3-6 and P3-7) belong to ADR-021 A1 (PR #684); this ADR does not describe them.

## 12. Amendment A1: code-server of one workspace through the gate (ADR-038 A1 CS1, task #1391)

This amends section 5 and invariant 5 for **workspaces** (ADR-038): the single `console.code_url` of section 5 stays for the host's own code-server; a workspace's code-server is reached **through the gate**, on the code host(s) (`console.code_hosts`), and **never on a published port**.

- **Route.** One template, `/w/{workspace}/{path}` (`codeRouteTemplate`), served **only** on a code host; a console host answers `404` for it and a code host answers `404` for every console route. The id is the exact shape of `workspace.ValidID` and is only a key into the Bridge's record. A path with an encoded slash, backslash, dot or NUL, a raw backslash or control byte, an empty, `.` or `..` segment, a second prefix, or no slash after the id is `404` before anything else.
- **Target (invariant 5, kept).** The upstream is the workspace's Unix socket `<state_dir>/<id>/code.sock` (the Docker provider's forwarder, ADR-038 7.4), returned by `CodeTargets.Resolve(id)` from the Bridge's own record (`RecordTargets`): the workspace must be **running**, its template must enable `apps.code_server`, and the path must be a socket (not a link) owned by the Bridge's uid. **No request value names a socket, a path of the host or another workspace**: the query is code-server's own text (bounded, printable, no escaped NUL) and is never read; no header that could name a target is in the forwarded allowlist (`Accept`, `Accept-Language`, `Accept-Encoding`, `Content-Type`, `If-None-Match`, `If-Modified-Since`, `Range`, `If-Range`, `User-Agent`, the four `Sec-WebSocket-*`, and `Origin` once validated). The gate secret, the identity pair, `Cookie`, `Authorization` and every `X-Forwarded-*` are dropped.
- **Order.** Method, path, then the three gates exactly as on the console routes (Host against the code hosts, Origin, secret, identity pair), then the body rule, **then** the record is asked. Nothing is asked of the record, and no transport is made, before the gates pass.
- **What is allowed beyond the console routes.** `GET`, `HEAD`, `POST`, `PUT`, `DELETE` and the WebSocket upgrade, because an editor needs them; any other method is `405`. A write and an upgrade must carry **exactly one `Origin` equal to `https://<code host>`** (a plain `GET` may have none, as everywhere); a body needs a known length up to 32 MiB (`413` above, `400` for an unknown length or `Expect`); the `Host` sent to code-server is the code host the request was admitted on, unchanged.
- **Response (an ALLOW-list, reviews #1426 and #1427, task #1430).** The response of a workspace process reaches the browser on the **shared** code origin, so only these headers pass: `Content-Type`, `Content-Length`, `Content-Encoding`, `Content-Range`, `Accept-Ranges`, `ETag`, `Last-Modified`, `Vary`, `Content-Language` and `Date`; on a `101` also the handshake (`Connection`, `Upgrade`, the three `Sec-WebSocket-*`). `Location` passes only on a redirect or a creation and only as a relative reference or an `https` URL of the code host the request came in on. **Everything else is dropped**, by name or not: `Set-Cookie` and `Set-Cookie2`, `Service-Worker-Allowed` (a workspace page could register a service worker with scope `/` over every `/w/<id>/` of the shared origin, and it outlives the workspace), `Clear-Site-Data` (it would wipe the editor state of every workspace), `Strict-Transport-Security`, `Refresh`, `Content-Security-Policy` and `X-Frame-Options`, `Alt-Svc`, `Link`, `Access-Control-*`, `Cross-Origin-*`, `Report-To`, `Content-Disposition` (downloads are off) and every header not named here. The gate then sets its own `Cache-Control: no-store`, `Referrer-Policy: no-referrer`, `X-Content-Type-Options: nosniff` and `Content-Security-Policy: frame-ancestors 'self'` (the editor's own frames are same-origin; nothing else may frame it), one value each; trailers are dropped. What this does and does not do: there is **no `Set-Cookie` header; a script can still set cookies** with `document.cookie` on the shared origin, and they are never forwarded to code-server (the `Cookie` request header is dropped), but the front proxy sees them.
- **Open risk and precondition (DESIGN-QUESTION 3 is with the maintainer; recorded, not decided).** All workspaces share one browser origin under `/w/<id>/`. A page served by workspace A (any process in A can serve HTML through code-server's own `/proxy/<port>/` under `/w/A/`) runs on the code origin and can `fetch` or open a WebSocket to `/w/B/`: the front proxy adds the secret and the identity pair to every request, and the `Origin` equals the code host, so every gate passes. The response allow-list does not close this and the request-side removal of `Cookie` does not either; **this is an open risk.** The reviews of #1419 (B and C) recommend a **host per workspace** (an exact, closed list of `<label>.<code domain>` hosts, not a wildcard admit; the label cannot be the id as it is, since `ws_` has an underscore) or one open workspace per operator session. **A precondition for wiring this surface to a real console is that this question is decided**; nothing here decides it.
- **Journal.** One line per request with the route template only, never a path or query; an allowed line carries the operator and the workspace id, a refusal carries neither.
- **Deep link.** `CodeLink.BuildWorkspace(admittedIDs, id)` returns `https://<code host>/w/<id>/?folder=/work` for an id of the right shape that is byte-equal to an admitted one, and nothing else.
- **Configuration.** `Options.Code` (hosts, targets) is opt-in: without it the gate is exactly as before. Each host is a plain lower-case DNS name that differs from every console host.
- **Not built (limitations and DESIGN-QUESTIONs are in ADR-038 A1 "As built: CS1").** The `cirak console serve` configuration keys and the dashboard's use of `BuildWorkspace` are not wired.

## 13. Amendment A2: workspace hosts for VS Code and for opened ports (ADR-038 A5, task #1734, revised by task #1760, PROPOSED)

This amends section 12 and answers its open DESIGN-QUESTION 3 the way D110 decided it: **a host per workspace**, not a path under one shared host. It writes no code; ADR-038 A5 is the contract and holds the reasons, the threats and the slices. What changes in this record, once the slices are built:

- **Names, exact (not a wildcard admit of anything).** A workspace host is `code--<label>` or `<port>--<label>`, or, for a public port, `pub--<token>`: one DNS label under `console.ws_domain`, where `<label>` is the 26 characters of a workspace id after `ws_`, `<port>` is 1024 to 65535 without a leading zero and `<token>` is 26 random base32 characters made for one publication (it does not carry the label). The shape is one anchored lower-case regular expression (A5 section 1); the host is compared byte-exact as in section 2, and a host that does not match, or whose workspace or port is not in the Bridge's record, is `404` before anything is dialled. `console.ws_domain` must not equal or sit under a console host or a code host. **D112: it is `ws.nevzatcirak.com`, under the console's own registrable domain**, which makes the cookie-name precondition below part of this amendment.
- **Section 2's three gates are replaced on these hosts by three others, in this order:** (1) Host shape and the Traefik secret `X-Cirak-Console-Gate` (unchanged), (2) the **signed login cookie** `__Host-cirak-ws` of that host (A5 2.2), (3) **Fetch Metadata and `Origin`** (A5 2.3). **No identity header is read on a workspace host**: a router without forward-auth that carries the secret has no valid cookie and sends the visitor to the console login. A request without a cookie is redirected (top-level navigation) or answered `401` (anything else); an unknown name is redirected the same way as a known one, so the redirect tells nothing.
- **Two new routes, both for a top-level navigation only** (`Sec-Fetch-Mode: navigate` and `Sec-Fetch-Dest: document`; a request without Fetch Metadata is refused). On a **console** host, `GET /ws-ticket?host=<name>&next=<path>` (behind the three gates of section 2, so behind forward-auth; at most 10 a minute per operator): it checks the host's shape and the record and applies the **path rule** (a whole path, one leading `/`, not `//` or `/\`, no control byte, no `%0d`, `%0a` or `%00` in any case, at most 512 bytes, else `/`) to `next`, and answers `302` to `https://<name>/__cirak/login?t=<ticket>`. The ticket is **signed and typed** (`"t":"ticket"`, a key derived from the key file for tickets and another for cookies, a strict closed decode), carries the host, the operator, **the return path** and a 30-second single-use jti, and the path rule runs again at redemption. On a **workspace** host, `/__cirak/login` is the gate's own and is never forwarded. The route table of the dashboard is unchanged and a test pins that it names neither.
- **A precondition of the surface, under D112.** The console's own cookies (oauth2-proxy and its CSRF cookie) must be `__Host-` named, because a workspace page can set `Domain=nevzatcirak.com`. `cirak config check` refuses `console.ws_domain` unless `console.ws_console_cookies` is `host_prefixed`, and `GET /ws-ticket` notices (one journal line, no refusal, so that a workspace page cannot turn it into a login denial of service) a request whose `Cookie` header carries an unprefixed `_oauth2_proxy` or `_oauth2_proxy_csrf`. Public ports (`console.ports_public`) are not switched on before the maintainer has looked at A5 DQ-P1 again (D112), and under the shared parent only by the value `shared_parent_accepted`.
- **What section 12 loses.** The route `/w/{workspace}/{path}`, `console.code_hosts` for workspaces, `CodeLink.BuildWorkspace`'s `/w/<id>/` form (it becomes `https://code--<label>.<ws domain>/?folder=/work`) and the shared code origin. The target (`<state_dir>/<id>/code.sock`, from the record, invariant 5), the request allow-list, the **response allow-list**, the 32 MiB body bound and the WebSocket rules stay for the editor. code-server's own `/proxy/<port>/` and `/absproxy/<port>/` are `404` on the editor host.
- **The application surface** has its own rules (A5 2.4 and 3.3): a request-header drop list (the login cookie, `X-Cirak-*`, `X-Auth-Request-*`, `X-Forwarded-*`, `Forwarded`, `Proxy-Authorization`), `X-Forwarded-Proto` and `X-Forwarded-Host` set by the gate, a response deny-list (HSTS, `Alt-Svc`, `Report-To`, `NEL`, `Refresh`, a `__Host-cirak` cookie, the `Domain` of every cookie), 16 concurrent requests per host, a 128 MiB request bound, and the per-port `siblings` switch (the same workspace's other ports only). A public host passes no cookie and no login header either way and has its own limits (A5 5); it does not exist unless `console.ports_public` is set.
- **The write path.** A new socket `console.ports_socket` with five POST templates under `/workspaces/{id}/ports` (open, close, public, private, settings), every check of the S5 amendment (Host, secret, identity pair, exact `Origin`, `X-Cirak-Console-Action: 1`, `Sec-Fetch-Site: same-origin`, no query, `application/json`, 1 KiB) and the same-user owner gate of ADR-040 3.1; `WriteTemplates` grows by five. The audit line names the operator, the workspace id, the port and the closed outcome, never a header, a path or a body. **Closing a port, switching it between private and public, and the end of a public port close that port's socket and its open connections.** A port that Chat opened (D113: private only) is announced by a fixed first-visit page (no script, `frame-ancestors 'none'`) that needs a same-origin confirm; closing removes the record entry and an `open` of an open port is a no-op.
- **Keys:** `console.ws_domain`, `console.ws_login_host`, `console.ws_key_file`, `console.ws_console_cookies`, `console.ports_socket`, `console.ports_public`, `console.ports_public_max_minutes`, `console.ws_drop_cookies` (A5 section 7). All optional; without `ws_domain` the gate is exactly as before.
- **Decisions and what is open (A5 section 9):** recorded: D112 (shared parent, one public port, the original `Host`), D113 (Chat opens private ports only). Open for the maintainer: DQ-P4 (keep-alive on the hop, D96) and DQ-P6 (what a public port may reach on the container's loopback: the editor on 8080 runs with `--auth none`). Nothing in this section is built.

## 14. Amendment A3: one console route that would approve an OAuth consent (ADR-039 S2, task #2013, PROPOSED, NOT BUILT)

**Status: nothing here is built.** ADR-039 S2 built the pairing-code path only: the one console step that would make a credential for `/mcp` waits for the maintainer's answer to the D137 DESIGN-QUESTION (ADR-039 section 10), because a **fresh GitHub login cannot be proven to the gate** with the documented oauth2-proxy and GitHub behaviour (no forced re-authentication, no authentication time in the forwarded response). This section is the amendment a later slice would carry, written now so that the review sees what is being asked.
- **One route, `POST` only,** on a **dedicated socket** (`console.oauth_socket`, `0700` directory, served by the Bridge, **never the admin socket**: the gate is internet-facing and must not be able to call an operation that makes a credential). One operation, `approve <request id> <fingerprint>`, with `approved_by` = the console identity pair of section 3 in its audit line, the request id, the client and the redirect, and the grant's owner.
- Every check of the S5 write amendment: `Origin` required and exactly `https://<console host>`, `X-Cirak-Console-Action: 1` once, `Sec-Fetch-Site: same-origin`, no query, `application/json`, a strict body of at most 4 KiB; plus a **per-request token** made by the Bridge for the pending request (bound to the request id and the console session, single use). Typing the fingerprint is not a CSRF defence (the attacker who starts the request knows it).
- **A second factor on the approval** that the Bridge can verify (not a GitHub re-login, which cannot be proven): this is the content of the DESIGN-QUESTION's option (b).
- The cookie's `SameSite` is read from the deployed configuration, not assumed.

## 15. Amendment A4: console login through a generic OIDC provider (LOGIN-OIDC, task #2020, D141, D144, PROPOSED)

A record, no code, rc.24: where a second (OIDC) login lives, how the gate checks a fresh login (`auth_time`), the identity `(iss, sub)`, the states of a provider and the way back in, and a checklist for Keycloak and Shyntr. See `ADR-031-A4-login-through-a-generic-oidc-provider.md`. It changes sections 2 and 3 only if its DESIGN-QUESTIONs are answered so.
