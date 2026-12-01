# ADR-031: Remote operator console (dashboard + session timeline + web VS Code behind OIDC)

Date: 2026-12-01. Status: **PROPOSED** (maintainer direction D43, 2026-12-01; task #692). Not accepted: the open
questions of section 9 need the maintainer. This document changes no code, no deployment and no other ADR; every
amendment it asks for (ADR-023 section 2, ADR-023 T11, the audit allowlist) is stated as a proposal and takes effect
only when this ADR is accepted and a slice of section 8 is merged.

**Maintainer direction D43 (2026-12-01):** see the dashboard through `nevzatcirak.com`; see every stage of the chats
in a proper interface; open the repository a session works in with an online VS Code; "do from the browser what I do
on my own machine". Maintainer decisions of the same day: **oauth2-proxy with GitHub** (Traefik forward-auth, only the
maintainer's GitHub account, GitHub MFA), **code-server** as a service of the `cirak` user, **separate hosts**:
`console.nevzatcirak.com` (dashboard), `code.nevzatcirak.com` (code-server), `cirak.nevzatcirak.com/mcp` unchanged.

## 0. Summary of the recommendations

1. **Exposure.** The dashboard keeps its `0700` Unix socket and gains **no** non-loopback listener. A small separate
   gate, `cirak console serve`, listens on the private address with TLS, accepts only GET/HEAD for a closed path set,
   requires **three** things (verified TLS hop, a shared-secret header, a non-empty allowlisted identity pair) and
   reverse-proxies to the socket (section 2).
2. **Identity.** The identity is read only after the gate passed; the allowlist is Cirak's own config, independent of
   oauth2-proxy's; every request is audited as who, when, which page template, outcome, never content (section 3).
3. **Timeline.** One page per session merges seven named sources in time order, from data the Bridge already holds or
   reads read-only; redaction and bounds reuse the dashboard's (section 4).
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
| (b) | The dashboard stays on its Unix socket. A tiny authenticated gate in Cirak (`cirak console serve`) listens on the private address and proxies to the socket. | **Recommended.** The dashboard's fence is untouched; the gate is a separate process that can be read in one sitting and fuzzed; a gate bug cannot reach writer state, only the read-only socket. |
| (c) | Traefik talks to the Unix socket directly (no gate). | Rejected: Traefik cannot reach a `0700` user socket across users and containers without widening the directory, and nothing would enforce the second defence layer. |

### Gate behaviour (`cirak console serve`, a separate process, same binary)

- Listens on `console.listen` (an RFC1918/ULA address, same address policy as `CIRAK_LISTEN`: no wildcard, no public,
  no name) with TLS (`console.tls_cert`, `console.tls_key`); it refuses to start without both. The Traefik backend
  transport verifies the certificate (`serversTransport`), as for the Bridge.
- Methods: `GET` and `HEAD` only. Paths: an explicit allowlist generated from the dashboard route table plus the new
  timeline routes (section 4); anything else is `404` before any upstream call. No request body is read.
- **Three gates, all required, evaluated in this order, every failure `403` with a fixed body and no echo:**
  1. **Host and Origin.** `Host` must equal one of `console.hosts` (default none: the gate does not start without it).
     An `Origin` must be `https://<that host>`; the gate removes `Origin` before the upstream call (the dashboard
     socket refuses any `Origin`).
  2. **Shared secret header** `X-Cirak-Console-Gate`: compared in constant time with the secret read from
     `console.gate_secret_file` (mode `0600`, owned by the service user; never an environment variable or argv value).
     A missing, empty or wrong value is refused **before** the identity headers are looked at.
  3. **Identity pair** (section 3): `X-Auth-Request-User` **and** `X-Auth-Request-Email`, both present, non-empty and
     matching the allowlist.
- The gate strips every inbound `X-Auth-*`, `X-Cirak-*`, `X-Forwarded-*`, `Forwarded`, `Cookie` and `Authorization`
  header before the upstream call and sends one header of its own, `X-Cirak-Operator`, for the dashboard's audit
  attribution. The dashboard on the socket never trusts it for access control (the socket's `0700` directory is the
  fence); it only displays it.
- Response headers add `Cache-Control: no-store` (repository content), `Referrer-Policy: no-referrer`,
  `X-Content-Type-Options: nosniff`; the dashboard's CSP (ADR-023 A1.6) is kept.

### Why a shared secret and not mTLS (and the one thing the secret does not prove)

- **Chosen: shared secret header injected by Traefik.** One value, one file on each side, rotated by replacing both;
  Traefik's `headers` middleware `customRequestHeaders` overwrites an identical client header ("Custom headers will
  overwrite existing headers if they have identical names", Traefik v2.11 headers middleware page, read 2026-12-01).
- **Alternative: mTLS** from Traefik (`serversTransport.certificates`). Stronger because no secret sits in a route
  file, but it adds a client CA, two certificate lifetimes and a `ClientCAs` path in the gate. Kept as the option for
  the maintainer to prefer (question 1); the gate's three checks would become "client certificate, identity pair,
  Host".
- **What the secret does not prove.** It proves the request went through the Traefik **router** that carries the
  `headers` middleware; it does **not** prove that router also carried `forwardAuth`. A route built without the
  forward-auth middleware but with the secret header would let a client supply its own `X-Auth-Request-*` pair that
  matches the allowlist (the allowlist values are the maintainer's email and login, which are not secret). This is the
  residual risk of recommendation 1; it is why (i) the secret is bound to the **same middleware chain** in the
  prepared ix-deployment change, with the chain declared once and used by both routers, and (ii) the acceptance
  checklist of section 7 includes the negative test "send a forged identity pair to the route with no session cookie".
- **Hardening to verify, not to rely on:** oauth2-proxy's alpha configuration can inject a fixed response header
  (`injectResponseHeaders` with a static value) which `authResponseHeaders` would then copy, so the secret could exist
  **only** on a successful auth response. UNVERIFIED: I did not read the alpha configuration page and the option
  semantics (static value support) are not confirmed; if it works it removes the residual risk above and the desk should
  prefer it.

### Documented behaviours the design depends on (sources, read 2026-12-01 by web fetch; output treated as data)

- Traefik forwardAuth v2.11 (`https://doc.traefik.io/traefik/v2.11/middlewares/http/forwardauth/`): "If the service
  answers with a 2XX code, access is granted, and the original request is performed. Otherwise, the response from the
  authentication server is returned." `authResponseHeaders` copies headers from the auth response onto the forwarded
  request, "replacing any existing conflicting headers". **Not documented: whether a client-sent header of the same name
  is removed when the auth server does not return it.** The page says nothing about it, so the gate requires **both**
  identity headers non-empty and the section 7 negative test is mandatory. `trustForwardHeader` and
  `forwardedHeaders.trustedIPs` at the entry point are how `X-Forwarded-*` are trusted; the gate ignores them.
  `maxResponseBodySize` exists in v2.11 and defaults to unlimited; set it. `tls.insecureSkipVerify` must stay `false`.
- oauth2-proxy (`https://oauth2-proxy.github.io/oauth2-proxy/configuration/overview`, `.../providers/github`; docs
  version 7.15.x, 2026): `--set-xauthrequest` sets `X-Auth-Request-User`, `-Groups`, `-Email` and
  `-Preferred-Username` response headers (`-Access-Token` only with `--pass-access-token`; do **not** pass the access
  token). `--reverse-proxy` makes it trust `X-Forwarded-*`, and `--trusted-proxy-ip` defaults to everything, so set it
  to the Traefik address. `--trusted-ip` "is an authentication bypass, not a list of trusted reverse proxies": it must
  stay unset. **The GitHub provider has no documented "one user only" option**: `--github-user` is an allow-list
  **addition** ("to allow users to login by username even if they do not belong to the specified org and team"); the
  documented restriction for one person is `--authenticated-emails-file` (one email) or an org/team. What
  `--github-user` does when it is the only restriction is **not documented**; do not rely on it. Cookie options:
  `--cookie-secure` (default true), `--cookie-samesite` (`lax`, `strict`, `none`), `--cookie-expire` (default 168 h),
  `--cookie-domain`, `--whitelist-domain`.
- The `/oauth2/auth` status codes and the Traefik example are **not on the pages I read** (UNVERIFIED here; the
  ix-deployment PR must verify them from the oauth2-proxy source or by a probe).

## 3. Identity and audit

- **What is consumed.** `X-Auth-Request-User` and `X-Auth-Request-Email`, only after gates 1 and 2 passed. The
  identity is the pair; both must match one entry of `console.allowed_identities` (a JSON array of
  `{"user": "<github login>", "email": "<primary email>"}` objects, at most 8; an empty list refuses every request).
  The allowlist is **Cirak's own**: oauth2-proxy's configuration is not trusted to be the only barrier.
  A GitHub login can be renamed and re-registered by someone else; the email is what GitHub verifies; requiring both
  narrows that, and question 3 asks the maintainer to confirm the match rule.
- **Shown in the UI.** The top bar shows the identity (`user`, display only, escaped) and a "signed out at the
  proxy" hint (a link to the oauth2-proxy sign-out URL from config, `console.signout_url`, https only).
- **Audit.** A new audit event `console_access` is added to the closed event allowlist (`audit.go` `auditEvents`,
  amendment of ADR-023 section 3/T-audit) with the attributes `operator` (the login), `route` (the **path template**,
  e.g. `/session/{harness}/{id}/timeline`, never the raw URL or query), `outcome` (`allowed` or `refused`) and
  `reason` for refusals (`host`, `origin`, `secret`, `identity`, `method`, `path`, `rate`). **No content, no query
  values, no session ids of refused requests, no header values.** Written by the gate to the Bridge's audit writer
  through the existing slog path (the gate is a separate process: it writes its own journal lines in the same
  shape; the dashboard's ring shows only the lines the Bridge process wrote, so the gate's lines are visible in the
  journal and, via the admin socket read (UNVERIFIED), in a later amendment; v1 does not claim the ring shows them).
- **Rate and size.** The gate applies a per-source-IP failure budget (10 refusals per minute, then `429` for a
  minute, counted on the refusal path only) and the dashboard's existing limits apply upstream (eight requests at a
  time, five seconds).

## 4. Session timeline ("every stage of the chats")

One page per session, `GET /session/<harness>/<id>/timeline?before=<cursor>&limit=<n>` (HTML) and
`GET /api/session/<harness>/<id>/timeline?...` (JSON twin), both through the same `Source` and redaction as the rest of
the dashboard. Only an **admitted** session (one `Sessions()` lists) has a timeline: an unlisted one is `404` before any
native call (ADR-023 T4), and `directory`/`workspace` query values sent to OpenCode are the ACL-validated root only.

### Items, in one ordered list (each carries `source`, `kind`, `time`, `time_source`, `id`)

| # | Item | Source (exact) | What is shown |
| --- | --- | --- | --- |
| 1 | MCP call from Chat | the audit ring `AuditSource` (`prompt_submission`, `interrupt`, `guard_release`, `session_create`) filtered by `session_id` | the event, outcome, error code, principal, `execution_id`; **the shape of the arguments, never values**: for `send_prompt` the prompt **length in bytes** and whether an idempotency key was present; nothing of the prompt text (the prompt text itself is shown as item 2 when the harness stored it). |
| 2 | Native user message | OpenCode `GET /session/:id/message` (`info.role == "user"`), Claude: the ADR-021 history store | the text, redacted and bounded |
| 3 | Native assistant message | the same route (`info.role == "assistant"`) | the text parts, redacted and bounded |
| 4 | Tool part | the `parts` of a message (`type` tool: read, edit, bash, ...) | the tool name and title, the state, **no tool output** by default; an output is available behind a per-item expand that applies the redactor and the byte cap |
| 5 | Diff | `GET /session/:id/diff?messageID=<id>` for the user turn; `/vcs/diff` labelled "working tree, not per turn" | file, status, additions, deletions; the patch through the existing diff view (ADR-023 section 5.2) |
| 6 | Execution state change | `Source.Executions()` of the session: created, running, a terminal state, with the execution id | state words from the fixed label maps |
| 7 | Liveness or permission marker | the ADR-017 report block and the permission wait already on the detail page (`liveness.go` `reportView`, `permView`) | "no progress for N", "awaiting a human", "native unavailable since"; the fixed sentences only |

### Ordering rule

Merge by `(time, source rank, source sequence)` where the source rank is the order of the table above and the sequence
is the item's position inside its own source. **Items of one source are never reordered relative to each other**
(a stable k-way merge), because native timestamps and the Bridge clock are different clocks; each item shows its
`time_source` (`native` or `bridge`), and a legend says that cross-source order within the same second is by rank, not
by cause. Items without a time (a diff keyed by message id) take the time of their message.

### Pagination, bounds and redaction

- Cursor pagination by item id, newest first with `limit` (default 50, maximum 100); a response cap of 512 KiB; a
  per-text cap of 8 KiB with a "truncated, N bytes more" marker; at most 5 native reads per page request (messages are
  fetched once per page window, not per item). A source that fails shows "unavailable" **for that source** and the
  rest of the page is served (the dashboard's `503` is only for a total failure).
- Redaction: every text item passes `Redactor.Redact` (the built-in list plus `CIRAK_DASHBOARD_REDACT_EXTRA`) **before**
  truncation, so a pattern cannot be split by the cut. The redaction count is shown per item. The page states
  "redaction is a convenience, a secret that matches no pattern is still shown" (as DASHBOARD.md already says); this
  surface is **remote**, so the rule is stricter than for the socket: tool outputs and `bash` command text are
  collapsed by default.
- **Interface additions (amendment of T11, proposed):** `Source` gains exactly one reader,
  `SessionTimeline(ctx, harness, id string, page TimelinePage) (Timeline, error)`; the method-set test is updated in
  the same slice, and a test still proves that no method of `Source` mutates.
- **UNVERIFIED:** the response shape of OpenCode `parts` (tool part fields, text part fields). ADR-023 recorded only
  `info.summary`; slice 3 step 0 must record the shapes from the pinned upstream source and fixture them before the
  merge code is written. The Claude items depend on ADR-021's history store gaining a read-only query (ADR-023 section
  1.4); until then the Claude timeline shows items 1, 6 and 7 and an explicit "history pending (ADR-021)" row.

## 5. "Open in VS Code" and the terminal

- **Deep link.** `https://code.nevzatcirak.com/?folder=<root>`, built **only** from a session's admitted root
  (`Session.Root` returned by `Sessions()`), percent-encoded, with no input from the request. The builder takes
  `(admittedRoots []string, root string)` and returns `ok=false` for a root that is not byte-equal to an admitted one,
  a relative path, a path with `..`, a NUL, a control character or a `?`/`#` that would survive encoding. The code
  host comes from `console.code_url` (https only, host must be in `console.code_hosts`). code-server's documented
  folder resolution order is the `workspace` query, then `folder`, then the command line (FAQ, read 2026-12-01).
  **The link is a convenience, not a confinement:** code-server can open any folder the `cirak` user can read.
- **code-server as a `cirak` user service, private address, TLS.** `--bind-addr <private ip>:<port>`, `--cert`
  and `--cert-key` (documented), user unit with `loginctl enable-linger` (UNVERIFIED for code-server; the pages
  document `systemctl --user enable --now code-server.socket` for socket activation and
  `code-server@$USER` for system units), `--disable-telemetry` and `--disable-file-downloads` (documented).
  `--disable-update-check`, `--disable-file-uploads`, `--disable-workspace-trust` and `--extensions-dir` were **not
  found** in the documentation I read; do not put them in a unit without checking `code-server --help` on the
  deployed version.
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
  exist. If the maintainer chooses `--auth none` (question 2), the stated residual is: the private port is protected
  only by the firewall instance `code` and Traefik's forward-auth, and any local process of any user that can reach the
  private address gets the `cirak` user's shell.
- **Separate cookie scope.** One oauth2-proxy instance **per host** with a host-only cookie
  (`console.nevzatcirak.com`, `code.nevzatcirak.com`), not one cookie for `.nevzatcirak.com`: code-server renders
  extension webviews, and a domain cookie would be reachable by a compromise of that host (whether the oauth2-proxy
  cookie is HttpOnly was not confirmed on the pages I read: UNVERIFIED). `cirak.nevzatcirak.com/mcp` gets **no**
  forward-auth: it keeps its bearer token (ADR-019) and is not part of this change.
- **Terminal commands, shown on the session page as text to copy (no button executes anything):**
  - OpenCode: `opencode attach http://127.0.0.1:4196`: **UNVERIFIED**. The port `4196` is the maintainer's; the
    `attach` subcommand and its argument form are from memory of the OpenCode CLI and were **not** checked against
    the pinned version (`148842ef`, ADR-023 section 1.2) or a running instance.
  - Claude Code: `claude --resume <session-id>`: **VERIFIED in the official sessions documentation** ("You can run
    `claude --resume <session-id>` from any directory", read 2026-11-30; lookup searches the current project and its
    git worktrees first). What is **not** verified is the behaviour when Cirak is running a prompt in the same session
    at the same time: ADR-021 D14 Q1 accepts the residual risk and tells operators not to resume concurrently; the
    page shows that sentence next to the command.

## 6. Invariants (a slice that breaks one is refused)

1. The dashboard keeps no non-loopback listener and no new route that mutates; the `Source` interface stays read-only.
2. Without the secret header **or** without an allowlisted identity pair, the gate answers `403` and makes **no**
   upstream call (a test counts upstream calls).
3. The gate's own listener refuses to start without TLS, a host list, a secret file and an identity allowlist.
4. No secret value (gate secret, token, password) appears in argv, environment, config files in the repository, logs,
   audit lines, pages or test output; the secret file is read once at start and compared in constant time.
5. No path is built from a request: the deep link and every native `directory` value come from the admitted session.
6. Audit lines carry the operator, the route template and the outcome; **never** content, query values or headers.
7. No Lokman code; D28 applies (token values only); no change to the two-user Claude mode or the MCP tool contract.

## 7. Deployment split

| Where | What |
| --- | --- |
| **cirak (this repository, slices of section 8)** | `cirak console serve` (gate), its config keys (`console.listen`, `console.tls_cert`, `console.tls_key`, `console.socket`, `console.hosts`, `console.gate_secret_file`, `console.allowed_identities`, `console.signout_url`, `console.code_url`, `console.code_hosts`; env `CIRAK_CONSOLE_*`, secrets only by file), the timeline routes and `Source.SessionTimeline`, the deep-link builder, the audit event, `docs/deploy/CONSOLE.md` (operator setup, acceptance checklist), `cirak doctor` checks for the new keys. The names are **proposals** until slice 1. |
| **ix-deployment (prepared by the desk; workers never touch it or the host)** | oauth2-proxy stacks (one per host, host-only cookies, `--set-xauthrequest`, `--reverse-proxy` with `--trusted-proxy-ip` set, `--authenticated-emails-file` with one email, no `--trusted-ip`, no `--pass-access-token`); the Traefik routers `console` and `code` with one shared middleware chain `forwardAuth` -> `headers` (secret) (`trustForwardHeader`, entry-point `trustedIPs`, `maxResponseBodySize`, `tls.insecureSkipVerify: false`); firewall instances `console` and `code` in `hb-firewall`; the code-server user unit template, certificate and the maintainer-set password; the user unit for `cirak console serve` and its `0600` secret file; DNS for the two hosts. |
| **Acceptance checklist (the desk runs it; record results, never guess)** | (1) no cookie -> redirect or `403`, no upstream call; (2) forged `X-Auth-Request-*` pair with no session cookie on the console route -> refused; (3) valid session, wrong identity -> refused and audited; (4) request straight to the private port without the secret header -> `403`; (5) `Origin` of another host -> refused; (6) `POST`, `PUT`, `DELETE` -> `405` or `404`; (7) code-server WebSocket works through Traefik with the Host unchanged; (8) `/mcp` still works with its bearer and has no forward-auth. |

## 8. Slices (at most five; one PR each; RED-first tests; mutants)

Each slice first writes its tests and watches them fail for the right reason (a stub that compiles and returns the
wrong answer), then the code. Mutants are applied to a sandbox copy, must compile, and each must be killed by a named
test; a survivor adds a test. `GOOS=darwin go build ./...` and `go vet` stay green (the gate is not Linux-only).

1. **S1 gate** (`cmd/cirak console serve`, `internal/console/gate.go`): the three gates, header stripping, the path
   and method allowlist, the proxy to the socket, TLS-only start.
   Tests: no secret, empty secret, wrong secret -> `403` and **zero upstream calls** each; correct secret with no
   identity -> `403`; `POST` -> `405`; a path outside the list -> `404` upstream-free; a spoofed
   `X-Cirak-Operator`, `Cookie` and `Authorization` are not forwarded; `Origin` of another host refused; start
   refused without TLS, secret file, hosts or allowlist; secret file with a mode wider than `0600` refused.
   Mutants: skip the secret compare; compare with `==` instead of constant time (flagged by a timing-shape test or
   `subtle` use check); check identity before the secret; let one empty header pass; forward `Cookie`; accept `POST`;
   skip the Origin check; default hosts to `*`.
2. **S2 identity and audit** (`internal/console/identity.go`, audit allowlist amendment): the pair match, the
   allowlist, the audit line.
   Tests: allowlisted user with the wrong email, wrong user with the right email, case and Unicode look-alikes
   (`user` compared byte-exact after trim, never case-folded), empty allowlist refuses all, more than 8 entries
   refused at start; the audit line has the operator and the **route template** and contains none of the query,
   header or body bytes (golden test with a hostile query string); a refused request logs the reason and no session id.
   Mutants: match user only; match email only; case-fold the user; log the raw URL; log a header value.
3. **S3 timeline data** (`internal/dashboard` `Source.SessionTimeline`, `timeline_merge.go`, the OpenCode and Claude
   readers): step 0 records the OpenCode `parts` shapes from the pinned source into the ADR section 4 note and
   fixtures; the stable k-way merge; pagination; per-source failure.
   Tests: golden merge of the seven sources with equal timestamps (rank rule), per-source order preserved under a
   hostile clock (a later item with an earlier time), cursor round trip with no duplicate or gap, `limit` clamp, one
   source failing leaves the others, an unlisted session -> `ErrNotFound` before any native call, the method-set test
   still proves read-only.
   Mutants: sort by time only (breaks per-source order); swap the rank; off-by-one cursor; ignore the `limit` clamp;
   call native before the ACL check.
4. **S4 timeline page and redaction** (`internal/dashboard` views, assets, the JSON twin): the page, the legend, the
   collapses, the caps.
   Tests: golden HTML and JSON for a fixture with a planted secret in a message, a tool command and a tool output (the
   output stays collapsed; every planted value is replaced in both forms); a pattern split by the 8 KiB cut is still
   redacted (redact-then-truncate); every text is escaped (a `<script>` title); the page has no new script origin and
   keeps the CSP of A1.6; the "Cirak does not see the chat text" note is present.
   Mutants: truncate before redact; skip the redactor for tool output; render a text unescaped; drop the cap.
5. **S5 deep link and docs** (`internal/console/deeplink.go`, `docs/deploy/CONSOLE.md`, `cirak doctor` keys, README and
   CONTRACTS pointers): the builder, the session page link and the terminal commands (as text), the operator runbook,
   the acceptance checklist of section 7.
   Tests: the builder refuses a root that is not admitted, a relative path, `..`, a NUL, a control character, a
   trailing-dot or case variant, an `https` host outside `console.code_hosts`; an admitted root round-trips with
   percent-encoding (spaces, `#`, `?`, non-ASCII); the session page shows the link only for a listed session; a docs
   test requires that no sentence claims the OpenCode `attach` form is verified.
   Mutants: skip the admitted-root check; build from the request; skip encoding; accept `..`; accept a code host
   outside the list.

## 9. Questions for the maintainer (five, with recommendations)

1. **Gate trust: shared secret header (recommended) or mTLS from Traefik?** Secret is simpler and rotates by replacing
   two files; mTLS leaves no secret in a route file but adds a client CA. Either way the three checks stay.
2. **code-server second factor: keep its own password (recommended) or `--auth none` behind forward-auth and the
   firewall?** The password costs one more login and removes the "reach the port, get a shell" residual.
3. **Identity match: require the GitHub login **and** the verified primary email (recommended), or the email only?**
   Logins can be renamed and re-registered; the email is what GitHub verifies; requiring both narrows both.
4. **Claude Code in the timeline: ship with items 1, 6, 7 and the "history pending (ADR-021)" row (recommended), or wait
   until ADR-021 gains the read-only history query?** Shipping first gives the OpenCode view now.
5. **code-server's user: keep the `cirak` user as decided (recommended by D43), or a second, lower-privilege user that
   can read only the project roots?** The `cirak` user's home holds Cirak's own secrets; a second user needs the
   file-permission work of ADR-021 two-user mode and is the safer, costlier option. No change is proposed here.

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
- **UNVERIFIED:** whether Traefik removes a client-sent identity header that the auth server does not return
  (the page is silent); `/oauth2/auth` status codes and a Traefik example (not on the pages); oauth2-proxy
  `injectResponseHeaders` static values; whether the oauth2-proxy cookie is HttpOnly; `--github-user` as the only
  restriction; the OpenCode `parts` shapes; the OpenCode `attach` command form; code-server's terminal user and
  `--auth none` semantics (no `--auth none` warning on the pages; no flag list for `--disable-update-check`,
  `--disable-file-uploads`, `--disable-workspace-trust`, `--extensions-dir`); code-server user-unit and linger
  instructions; the code-server version and release date (not on the pages); Traefik `addAuthCookiesToResponse` is
  not in v2.11 and is not used.
- **Sources (all read 2026-11-30 or 2026-12-01):** Traefik v2.11 forwardAuth and headers middleware pages;
  oauth2-proxy overview and GitHub provider pages (docs 7.15.x); code-server guide, FAQ and install pages; Claude Code
  sessions page; the repository files cited in section 1.
- The merge ordering across clocks is a presentation rule, not a causal order; the legend says so.
