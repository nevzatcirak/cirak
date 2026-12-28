# ADR-039: OAuth for the claude.ai connector

Date: 2026-12-16. Status: **ACCEPTED** by D75 (maintainer, 2026-12-17: every section 9 recommendation, see "Decided (D75)" there); it was PROPOSED (D72 item 5: "write an ADR (ADR-039) evaluating OAuth for the claude.ai connector so rotation is no longer manual;
proposal only, no implementation", issue #117). This record writes no code and changes no default. It takes up ADR-019 option (3), which ADR-019 kept as "the
long-term option" that "needs its own ADR and security review". Task #1204.

Preserves ADR-010 (single writer), ADR-019 option (2) as decided, and the single configured principal of the H3 remote HTTP contract. It does **not** preserve
the remote boundary (`internal/security/remote.go`) unchanged: option (B) makes several of its rules depend on the mode, listed in section 5.1, which change the
H3 contract and need the maintainer's sign-off (DESIGN-QUESTION 5). Amends nothing until the maintainer answers section 9.

**Revision 1 (task #1213, after review #1212 A).** Status stayed PROPOSED then; DESIGN-QUESTIONs 1 to 6 stayed open, and no D-item changed. The changes were:
- **Refresh rotation has a bounded grace** for a lost response or two concurrent refreshes, and a refresh is one atomic read-rotate-write (section 4 (B),
  S1, S3; new DESIGN-QUESTION 7 on the window) (#1212 P2-1).
- **The pairing code has a stated strength,** a global cap of wrong tries, a lockout of `/authorize`, a binding to one authorization request, and a consent page
  that shows what is approved (section 4 (B), S1, S2) (#1212 P2-2).
- **The boundary changes are named** (new section 5.1, S0 and S4 tests, DESIGN-QUESTION 5); the header no longer says the boundary is preserved, and S0's
  query-string test is scoped to the paths that keep the rule (#1212 P2-3).
- **The facts:**
  - the newest MCP revision is 2026-07-28 (DCR deprecated there; the priority order);
  - `client_credentials` is confirmed unsupported;
  - the callback serves the hosted apps only, and Claude Code uses a loopback redirect;
  - `state` and the consent form token are specified;
  - claude.ai's behaviour on a failed refresh and its token lifetimes are marked UNVERIFIED (#1212 P3-1 to P3-5).

## 1. Problem

The claude.ai custom connector authenticates to the Bridge with **one static bearer token** in a request header. Rotating it is manual and costs three things:

1. **A new secret and a Bridge restart.** `cirak token rotate` writes a fresh token to a new `0600` file and points the configuration at it with a `token.expires`
   (168 h by default); "It takes effect at the next Bridge restart (ADR-019) and the connector must be added again" (`cmd/cirak/token.go:26-28`). The token and
   its expiry are read once at startup (ADR-019 section 1; the expiry is enforced on every request, `internal/security/remote.go:128-129`). A restart resets the
   memory-only registries (the idempotency registry and the hourly counter, `docs/CONTRACTS.md:1475`), so each rotation is also an ADR-010 writer restart.
2. **Removing and re-adding the connector.** A request-header value cannot be edited in place (ADR-019 section 2; `docs/H3_CONNECTOR_GUIDE.md:172`).
3. **A hard calendar.** The expiry is bounded by `limits.token_max_lifetime` (default `24h`, ceiling `720h`; `internal/config/schema.go:144`,
   `internal/security/remote.go:27-29`). D72 item 4 (`cirak token rotate --valid-for <dur>`, task #1203, merged in PR #1207, `804b86b`) lets the operator pick up
   to that ceiling: rotation becomes rarer, **not** automatic. At the expiry every request, the right token included, gets `401 invalid_token`
   (`internal/security/remote.go:128-129`).

The authentication itself is a constant-time compare of exactly one `Authorization: Bearer` header (`internal/mcp/server.go:438-442`) after the boundary check
(`internal/mcp/server.go:429`). The contract says so: "This is fixed-header auth, not OAuth" (`docs/CONTRACTS.md:182`).

## 2. Verified facts (official sources, retrieved 2026-12-16 through read-only fetches; the output was treated as data)

**claude.ai custom connectors.** Sources:
- the help center article "Getting started with custom connectors using remote MCP"
  (https://support.claude.com/en/articles/11175166-getting-started-with-custom-connectors-using-remote-mcp);
- "Authentication for connectors" (https://claude.com/docs/connectors/building/authentication);
- "Building connectors" (https://claude.com/docs/connectors/building);
- for Claude Code, "Connect Claude Code to tools via MCP" (https://code.claude.com/docs/en/mcp).

The help center article https://support.claude.com/en/articles/11503834-building-custom-connectors-via-remote-mcp-servers answered **404** and was not used.
- **Three sign-in options:** "OAuth", "API key" or "No sign-in" (help center). The static credential is a header: "Authorization: Bearer" (Claude adds `Bearer`)
  or a "Custom header" (non-standard header names need approval). The authentication page lists `static_headers` on Free, Pro, Max, Ultra, Team and
  Enterprise, and `none` as "Supported by default". *Change since ADR-019:* ADR-019 (2026-11-06) read request headers as "a limited set of organizations"; the
  pages read today list the static header for every plan. Whether the maintainer's account shows it was **not** checked.
- **OAuth client registration:** "Automatic registration (DCR)", "Claude's OAuth client (CIMD)" and "Your own OAuth client" (the client ID, and the client secret
  if the server issued one) (help center).
- **Flow:** PKCE with `code_challenge_method=S256` on every authorization request (authentication page).
- **Callback, per client** (authentication page):
  - The hosted apps (claude.ai web, Desktop, mobile and Cowork) "register exactly this redirect URI: `https://claude.ai/api/mcp/auth_callback`".
  - **Claude Code** is different: it uses an RFC 8252 loopback redirect, "an ephemeral port that varies per session, such as
    `http://localhost:3118/callback`", so the server must "accept a loopback redirect on any port". Its CIMD declares `http://localhost/callback` and
    `http://127.0.0.1/callback`, "so match both with the port component ignored".
  - The Claude Code page offers a fixed `--callback-port` and a pre-registered `--client-id` / `--client-secret`. That page was read in summary form only, so
    those flag names are **not** quoted here as verified.
- **Spec revisions:** "Claude follows the 2025-03-26, 2025-06-18, and 2025-11-25 authorization specifications" (building page, read 2026-12-16 and confirmed the
  same day by review #1212).
- **Refresh** (authentication page):
  - "Claude refreshes tokens reactively on a `401` response, and proactively up to five minutes before the stored expiry".
  - It "appends `offline_access` when your authorization server metadata lists it in `scopes_supported`".
  - It waits up to 30 s for a refresh request, and 10 s for discovery and token requests.
  - The server must "return the new refresh token in the same response that invalidates the old one".
  - The server must answer `invalid_grant` "when a refresh token is no longer valid".
  - "Rotate refresh tokens for public-client connections. DCR registers Claude as a public client, and CIMD normally does too."
- **UNVERIFIED (not stated on the pages above):**
  - what claude.ai does when a refresh fails (a re-authorization prompt, a silent disconnect, or an error to the user);
  - any access or refresh token lifetime it expects or caps.

  S6 must observe both.
- **Egress:** the connection comes from Anthropic's cloud, not the user's device; a private or VPN-only server "won't connect"; the URL must be on port 443; the
  IP list is https://platform.claude.com/docs/en/api/ip-addresses (help center).
- **No machine-to-machine grant (confirmed 2026-12-16):** "A machine-to-machine `client_credentials` grant, where a token is issued with no user, isn't
  supported" (authentication page). A human signs in at least once.

**MCP authorization specification.**

The **newest revision is 2026-07-28** (https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization). The "latest" alias
(https://modelcontextprotocol.io/specification/latest/basic/authorization) serves the same text and links to 2026-07-28. Read for this record, on 2026-12-16:
- that authorization page;
- its "client registration" page (https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization/client-registration);
- its "security considerations" page (https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization/security-considerations).

The earlier revisions are https://modelcontextprotocol.io/specification/2025-11-25/basic/authorization and
https://modelcontextprotocol.io/specification/2025-06-18/basic/authorization. **Claude itself follows revisions up to 2025-11-25** (above), so (B) must satisfy
2025-11-25. Where 2026-07-28 says more, it is noted.

The rules:
- "Authorization servers **MUST** implement OAuth 2.1" (2025-06-18, 2025-11-25).
- PKCE: "MCP clients **MUST** use the `S256` code challenge method when technically capable", and they refuse when `code_challenge_methods_supported` is absent
  (2026-07-28; 2025-11-25 says the same).
- "MCP servers **MUST** implement OAuth 2.0 Protected Resource Metadata" (RFC 9728). The 401 carries `WWW-Authenticate`; 2025-11-25 also allows the well-known
  URI alone.
- Authorization servers "**MUST** provide at least one of" RFC 8414 metadata or OpenID Connect Discovery 1.0 (2025-11-25).
- **Client registration:**
  - In 2026-07-28: "**Deprecated**: Dynamic Client Registration is deprecated as of protocol version `2026-07-28`"; it stays "**MAY**"; "New implementations
    should use Client ID Metadata Documents instead".
  - In 2025-11-25, DCR is "**MAY** support … for backwards compatibility"; in 2025-06-18 it was "**SHOULD**".
  - Clients supporting all options "**SHOULD** use the following priority order": pre-registered client information, Client ID Metadata Documents, DCR as a
    fallback, prompting the user (2026-07-28).
  - *The task text named DCR "as the MCP spec requires"; it is optional since 2025-11-25 and deprecated in 2026-07-28, and this record does not build it.*
- **Resource indicators:**
  - "MCP clients **MUST** implement Resource Indicators" (RFC 8707); the `resource` parameter "**MUST** be included in both authorization requests and token
    requests" (2026-07-28).
  - Servers "**MUST** validate that access tokens were issued specifically for them as the intended audience".
  - "The MCP server **MUST NOT** pass through the token it received from the MCP client".
- **Redirects and `state`:**
  - "Authorization servers **MUST** validate exact redirect URIs against pre-registered values".
  - "All redirect URIs **MUST** be either `localhost` or use HTTPS".
  - "MCP clients **SHOULD** use and verify state parameters".
  - The client applies the RFC 9207 `iss` check, so the authorization response carries `iss` (2026-07-28).
- **Refresh tokens:**
  - "For public clients, authorization servers **MUST** rotate refresh tokens" (2026-07-28 security considerations).
  - Re-use detection and a grace period: **not stated** in the spec pages read.
- The authorization server "may be hosted with the resource server or a separate entity".

## 3. Constraints of this deployment

- **One operator, one principal.** The Bridge serves one configured principal with an immutable ACL (`server.principal`, `internal/config/schema.go:67`; the H3
  contract). OAuth here is **not** per-user identity: a grant authorizes the one principal, and the audit gains a grant ID, never a second identity.
- **The boundary admits one path.** `Remote.Check` refuses every path but `/mcp` and any query string (`internal/security/remote.go:126`). Every OAuth endpoint
  is a new public path through it, and `/authorize` needs a query string (section 5.1).
- **Reachable from Anthropic's cloud only in practice.** The endpoint is public HTTPS on 443 (section 2), today behind the operator's own TLS (the Bridge's TLS or
  the reviewed proxy examples, `docs/H3_CONNECTOR_GUIDE.md:102-110`).
  - The OAuth consent page is opened by the operator's **browser**: a top-level navigation to `/authorize`, then a form posted back to the same origin, then a
    redirect to `claude.ai`.
  - `/token` is called by Anthropic's servers, with no `Origin`.
  - So the existing "absent or equal" `Origin` rule can stay for every path (section 5.1).
- **No new long-lived daemon by default** (ADR-023 / ADR-029 posture: one binary, user services). An external identity provider is a second service to run,
  patch and back up.
- **Restarts are expensive** (ADR-010 / section 1): the point of OAuth here is rotation **without** a restart.

## 4. Options

### (A) Keep the bearer header, with `--valid-for` (D72 item 4)

The operator chooses the lifetime up to `720h` (`limits.token_max_lifetime`); `cirak doctor` warns from 5 days before the expiry (D72 item 4).
- **Cost:** a restart and a connector re-add at least every 30 days; the leak window is the chosen lifetime; revocation is a restart with a new token.
- **Effort:** built (#1203, PR #1207).
- **Does not meet D72 item 5's goal** ("rotation is no longer manual"); it is the fallback and the migration source.

### (B) A minimal OAuth 2.1 authorization server inside the Bridge

The Bridge becomes its own authorization server and resource server, for one client and one principal.

**Clients served:** the hosted apps (claude.ai web, Desktop, mobile, Cowork), through their one fixed callback. **Claude Code is not served**: its RFC 8252
loopback redirect on a per-session port would need a second redirect rule (any port on `localhost` / `127.0.0.1`). That is a separate decision, outside this
record (section 8).

- **Metadata:**
  - `/.well-known/oauth-protected-resource` (RFC 9728): `resource` = the public origin + `/mcp`, `authorization_servers` = the public origin.
  - `/.well-known/oauth-authorization-server` (RFC 8414): `issuer`, `authorization_endpoint`, `token_endpoint`, `code_challenge_methods_supported: ["S256"]`,
    `grant_types_supported: ["authorization_code", "refresh_token"]`, `token_endpoint_auth_methods_supported`, `scopes_supported` including `offline_access`,
    and `authorization_response_iss_parameter_supported: true` (the authorization response carries `iss`, RFC 9207).
  - The `401` of `/mcp` carries `WWW-Authenticate: Bearer resource_metadata="…"`.
- **Client:** **pre-registered** ("Your own OAuth client", section 2; the first entry of the spec's priority order).
  - `cirak oauth client` prints a client ID that the operator pastes into claude.ai once. If chosen, it also writes a secret to a `0600` file, never printed.
  - The only admitted `redirect_uri` is `https://claude.ai/api/mcp/auth_callback`, byte for byte.
  - No DCR endpoint and no CIMD fetch unless DESIGN-QUESTION 2 says otherwise.
- **Authorization request and `state`:**
  - `GET /authorize` takes only the known parameters (`response_type=code`, `client_id`, `redirect_uri`, `code_challenge`, `code_challenge_method=S256`,
    `resource`, `state`, `scope`), each at most once and size-bounded.
  - A valid request becomes a **pending authorization request** with a random request ID, held in memory for 10 minutes. At most 3 are pending at once; a
    fourth is refused.
  - `state` is stored as received and returned in the redirect **byte for byte** (no decoding, trimming or re-encoding), together with `code` and `iss`.
- **Consent (who may approve, and what):**
  1. The consent page shows what would be approved: the client ID, the redirect URI, the `resource`, and a **fingerprint of the PKCE challenge** (the first 8
     characters, Crockford base32, of the SHA-256 of `code_challenge`).
  2. On the host, the operator runs `cirak oauth pair`. It lists the pending requests with the same client, redirect and fingerprint. The operator picks the one
     whose fingerprint matches the browser's, and the command prints a **pairing code bound to that one request**. A code can be spent only by the request it
     was issued for: the first and only request that uses it.
  3. The operator types the code into that page.

  The pairing code:
  - **Strength:** 10 characters from the 32-symbol Crockford base32 alphabet (no `I`, `L`, `O`, `U`), from the system CSPRNG: 50 bits.
  - **Life:** single use; it expires with its request (10 minutes at most); never logged; only its hash is held.
  - **Guessing:**
    - A **global** cap of 3 wrong tries for a code (counted across all sources, not per address) invalidates the code and its request.
    - After 3 invalidated codes within one hour, `/authorize` is **locked**: it answers `429` to every request until the operator runs `cirak oauth unlock`.
      The lockout is announced in the audit and by `cirak doctor`.
  - **Effect:** nobody without shell access to the Bridge user can complete a sign-in, so a claude.ai organization member cannot connect on their own.
  - **Consent form token:** the consent form carries a single-use token, an HMAC over the request ID and the `code_challenge` under a per-process key. A form
    posted with another request's token, a spent token, or no token is refused. One request yields at most one code.
- **Tokens:**
  - The authorization code is single use, about 60 s, bound to the PKCE S256 challenge, the client, the redirect URI and the `resource`.
  - The access token is opaque and random, about 1 h, with its audience bound to the resource (RFC 8707 `resource`).
  - The refresh token is opaque and **rotated on every use**.
  - Only hashes are stored, in a `0600` file under the state directory, so grants survive a restart. **No restart and no re-add for rotation:** Claude refreshes
    by itself (section 2).
- **Refresh: atomic, with a bounded grace** (#1212 P2-1).
  - **Atomic:** one refresh is **one atomic read-rotate-write**. Under the grant's lock it reads the grant, checks the presented token, makes the new pair,
    writes the store (temp file, `fsync`, rename) and only then answers. Two concurrent refreshes are serialized; neither sees a half-written grant.
  - **Grace:** the **immediately previous** refresh token stays usable for a short grace window (DESIGN-QUESTION 7; recommended 60 s, which covers Claude's 30 s
    refresh timeout and one retry). Used inside the window, it is answered with **the same new pair** that the first use produced (an idempotent replay, not a
    third pair). The pair's clear text is held **in memory only**, for the window, and never written.
  - **Revocation:** the previous token after the window, or any older token, is treated as theft and **revokes the whole grant**.
  - **Lost response and concurrent refresh:** both are covered. A retry of a lost response, or Claude's reactive (401) and proactive (5 minutes before expiry)
    refreshes overlapping, gets the same answer.
  - **Restart inside the window:** the replay is gone. The previous token is then answered `invalid_grant` **without** revoking the grant, and the next refresh
    with the current token still works. If Claude never received the current token, it must sign in again (UNVERIFIED how claude.ai shows that, section 2).
- **Resource check:** `/mcp` accepts an access token that is known, unexpired, unrevoked and has the right audience. The store is read per request (or through a
  short cache), so `cirak oauth revoke` takes effect without a restart.
- **Effort:** large and security-critical (a new public surface, a consent page, a token store), but bounded: one client, one principal, two grant types, no
  OpenID Connect, no user database.

### (C) An external identity provider in front (for example Keycloak)

A separate authorization server (Keycloak or another IdP) issues JWT access tokens, and the Bridge becomes a resource server only. It serves RFC 9728 metadata
pointing at the IdP and validates the issuer, audience, expiry and signature against the IdP's JWKS. The spec allows the split (section 2).
- **Cost:**
  - a second service with its own database, upgrades, TLS and backups on a single-user host;
  - a JWKS fetch path and key rotation in the Bridge;
  - the operator's IdP login on the internet.
- **Not verified here:** whether a given IdP's registration support matches what claude.ai sends. It would be an acceptance step.
- **Effort:** medium in the Bridge, large in operations.

## 5. Threat model deltas (against today's bearer header)

| | (A) bearer + `--valid-for` | (B) built-in OAuth | (C) external IdP |
|---|---|---|---|
| Leak window of a stolen credential | up to the chosen lifetime (≤ 720 h) | access token ≈ 1 h; refresh token rotating, previous one valid only for the grace window (≈ 60 s), revocable | access token per the IdP (minutes); refresh per the IdP |
| Revocation | restart with a new token, re-add the connector | `cirak oauth revoke`, no restart | at the IdP; the Bridge sees it at the access token's expiry (unless it introspects) |
| Public surface | `/mcp` | `/mcp`, two metadata documents, `/authorize`, `/token` | `/mcp` and one metadata document on the Bridge, plus the whole IdP |
| New attack classes | none | see the list after the table | the same at the IdP, plus JWT validation errors (`alg`, `aud`, `iss`) and JWKS fetch failures in the Bridge |
| Secrets at rest | the token file (`0600`) | hashes of codes and tokens; the client secret only if a confidential client is chosen | the IdP's signing keys and user store |
| Audit | principal and outcome | plus grant ID, client ID, refresh, grace-replay, re-use, wrong-code and lockout events (never a token, a code or a hash of one in logs) | the IdP's logs plus the Bridge's audience/issuer outcomes |
| Restarts for rotation | one per period, an ADR-010 writer restart each | none | none |

New attack classes under (B), each with its control:
- **Consent CSRF:** the single-use form token bound to the request and the challenge.
- **Code interception:** PKCE S256, client, redirect and `resource` binding, 60 s single use.
- **Open redirect:** one exact `redirect_uri`.
- **Refresh-token theft:** rotation, re-use revocation, and a grace window of the previous token only.
- **Guessing the pairing code:** 50 bits, a global cap of 3 tries per code, the `/authorize` lockout.
- **Consent phishing:** the code is bound to one request, and the page and `cirak oauth pair` show the same fingerprint.
- **Flooding of `/token` and `/authorize`:** size and rate limits, at most 3 pending requests.

What no option changes:
- the native harness stays on loopback;
- the single principal and its ACL;
- no token in URLs or logs;
- `Cache-Control: no-store` on every answer of the boundary (`internal/security/remote.go:116`);
- the token-passthrough ban (the Bridge never forwards the client's token to OpenCode or Claude).

### 5.1 Boundary rules that become mode-dependent under (B) (#1212 P2-3)

In `bearer` mode every rule below stays exactly as it is today. In `oauth` and `both` modes:

| Rule today | Where | Under (B) | RED test |
|---|---|---|---|
| Every path but `/mcp` is refused (`400`) | `internal/security/remote.go:126` | Admitted paths: `/mcp`, the two `/.well-known/…` documents, `/authorize` (GET and the consent POST), `/token` (POST). Anything else stays `400`. | S0: in `oauth` mode each new path is admitted and `/other` still answers `400`; in `bearer` mode the new paths answer `400` as today |
| Any query string is refused | `internal/security/remote.go:126` | A query is admitted **only** on `GET /authorize`, with the known parameters, each once. `/mcp`, `/token`, the consent POST and the metadata documents still refuse any query. | S0: a query on `/mcp`, `/token` or a metadata document answers `400`; `GET /authorize` with a repeated or unknown parameter answers `400` |
| After the static token's expiry **every** request gets `401 invalid_token` | `internal/security/remote.go:128-129` | The expiry gate applies per credential kind. The static expiry stops only requests that carry the static token. In `both`, a lapsed static token does not stop OAuth access tokens or the OAuth endpoints. In `oauth` there is no static expiry. | S4: in `both`, after the static expiry, the static token gets `401 invalid_token` and a valid access token is still accepted |
| Startup needs a future static expiry within the maximum lifetime | `NewRemote` → `newRemoteAt`, `internal/security/remote.go:79-93` | In `oauth` mode there is no static token, and startup does not require `token.expires`; in `both` and `bearer` it does, as today. | S0: `oauth` mode starts with no `token.expires`; `bearer` mode without it still refuses to start |
| An empty static token answers `500 server misconfigured` | `internal/mcp/server.go:432-433` | In `oauth` mode an empty static token is the normal state: `/mcp` checks the access token, and the `500` stays only for `bearer` and `both`. | S4: `oauth` mode with no static token accepts a valid access token and answers `401` (not `500`) without one |
| `Origin` absent or equal to the configured origin; exact `Host`; TLS | `internal/security/remote.go:115-125` | **Unchanged** for every path (section 3: navigation, same-origin form post, server-side `/token`). | S0: `/authorize` and `/token` with a foreign `Origin` or a second `Host` answer `403` |

These change the **H3 remote HTTP contract** ("no query string, a single Authorization header and an unexpired credential … This is fixed-header auth, not
OAuth", `docs/CONTRACTS.md:178-182`). The slice that builds them updates that contract, and they need the maintainer's sign-off: DESIGN-QUESTION 5.

## 6. Migration (if B is chosen)

1. Ship (B) behind a new key `auth.mode` = `bearer` (the default, today's behaviour) | `oauth` | `both`.
   - With `both`, `/mcp` accepts the static token **or** a valid access token, so the operator can add the OAuth connector beside the header connector and
     remove the header connector afterwards.
   - The static token's expiry stops only the static token (section 5.1).
2. Run `cirak oauth client` and add the connector in claude.ai with "Your own OAuth client". When claude.ai opens the consent page, run `cirak oauth pair`, check
   the fingerprint, and type the code.
3. After one week of refreshes seen in the audit, set `auth.mode=oauth` and remove the token file; `cirak doctor` then warns about a leftover `token.file`.
4. **Rollback:** `auth.mode=bearer`, `cirak token rotate`, re-add the header connector (today's procedure). The grant store is left in place and ignored.

## 7. Sliced plan with RED tests (only after the maintainer chooses B)

| Slice | What | RED tests first |
|---|---|---|
| S0 | `auth.mode` key (`bearer` default), the two metadata documents, the boundary changes of section 5.1 (paths, query, startup); the `/mcp` `401` names `resource_metadata` | see the list after the table |
| S1 | Grant store (hashes only, `0600`, temp file + `fsync` + rename), the per-grant lock, `cirak oauth client` / `cirak oauth pair` / `cirak oauth unlock` | see the list after the table |
| S2 | `/authorize` with the consent page | see the list after the table |
| S3 | `/token`: code exchange and refresh rotation with the grace window | see the list after the table |
| S4 | `/mcp` resource check and the per-credential expiry gate | see the list after the table |
| S5 | `cirak oauth revoke` / `list`, doctor lines | `list` shows grant IDs and times only; doctor warns on a leftover token file in `oauth` mode, on a grant store that is not private, and on a locked `/authorize` |
| S6 | Live check runbook (evidence only) | — (see the list after the table) |

RED tests per slice:
- **S0:**
  - `bearer` mode serves no new path (`400`) and behaves byte for byte as today.
  - `oauth` mode serves both documents, with `resource` equal to the configured origin + `/mcp` and `code_challenge_methods_supported` exactly `["S256"]`.
  - The section 5.1 rows of S0: new paths admitted, `/other` `400`; a query refused on `/mcp`, `/token` and the metadata documents; `oauth` starts without
    `token.expires`; a foreign `Origin` or a second `Host` `403` on the new paths.
- **S1:**
  - No token, code or pairing code appears in stdout (except the one code `cirak oauth pair` prints), in logs, or in the store in clear.
  - A store that is not `0600` or not owned by the service user refuses startup.
  - A pairing code is 10 Crockford base32 characters from the CSPRNG.
  - `cirak oauth pair` lists only pending requests, with the client, redirect and challenge fingerprint, and binds the code to the chosen one.
  - A code works once and dies with its request after 10 minutes.
  - Two concurrent rotations of one grant are serialized: a test with a store that blocks inside the write shows that neither returns a pair before the other's
    write is complete, and the store ends with exactly one current token.
  - **S1 as built, after security review #1990 (task #1993; the bounds are the record):**
    - **One writer at a time across processes.** Every change of the file (the Bridge's rotation, `cirak oauth revoke`, `client`, `unlock`) takes `flock` on `<store>.lock`
      (a `0600` file in the private directory, bounded wait of 5 s, then the closed error "another process holds the store's lock"), re-reads the file as it is
      then, changes a copy, writes it atomically, and only then commits in memory. A `revoke` that lands inside another process's write waits and applies to the new file;
      it is never overwritten. Reads (`Lookup`) take no inter-process lock: a rename is atomic, and the stamp check re-reads a replaced file.
    - **A removed file is an empty store.** A store file that existed and is gone is read as EMPTY (never the old memory), so deleting it cuts every token off at once,
      without a restart.
    - **Dead records do not fill the store.** A revoked or expired grant is a tombstone for the audit: dropped when it has been dead for 7 days, and only the 16 most
      recently dead are kept whatever their age; dead records count against no limit. The limits that remain are 3 live grants per owner (`too many grants for this
      owner`) and 64 grants / 8 clients in the file (`the store holds its limit of live clients or grants`, which names the remedy). `cirak oauth client --delete <id>`
      retires a client and revokes its grants in one write (a leaked client secret).
    - **Redirect URIs are checked at registration:** absolute `https` (`http` only for `localhost`, `127.0.0.1`, `::1`), no fragment, no userinfo, no duplicate, at most 8.
    - **Stated limits for the slices that wire the store:** `cirak oauth pair` must run inside the Bridge process (the pairing key and the codes are in its memory) and
      no unauthenticated path may call `Pairing.Issue` (it resets the try count); S2 passes the configured owner list to `Open` (the command line of S1 takes one `--owner`, so
      a store with two owners opens only through the Bridge); S4's read path must not wait behind a rotation's disk write (S1 holds one mutex over both); only the store's
      own directory is checked for being private, not its ancestors.
- **S2:**
  - Refused: a `redirect_uri` that differs by one byte, a missing or `plain` PKCE method, an unknown client, a missing `resource` or one that is not this server,
    and a repeated or unknown parameter.
  - A fourth pending request is refused.
  - `state` comes back byte for byte (with percent-encoded, `+` and non-ASCII values), with `iss`.
  - The page shows the client, redirect, `resource` and the fingerprint that `cirak oauth pair` shows.
  - A wrong pairing code refuses without telling which part was wrong.
  - The third wrong try for a code, **from different source addresses**, invalidates the code and its request (a fourth try with the right code fails).
  - After 3 invalidated codes in an hour `/authorize` answers `429` until `cirak oauth unlock`.
  - A code issued for request A is refused on request B.
  - A form token from another request, a spent one, or none is refused.
  - One request yields at most one code.
  - The page carries `frame-ancestors 'none'`.
- **S3:**
  - A code works once and only with its verifier and its `resource`; a token with another audience is not issued.
  - A refresh token works once.
  - **Lost response:** the previous refresh token presented again within the grace window gets the **same** new pair, and the grant stays valid.
  - **Concurrent refresh:** two refreshes with one token, sent together, both get the same pair.
  - The previous token after the window, or an older token, revokes the grant (the next access token is refused).
    **Acceptance item (review #1990 P3-1):** S1's `Rotate` only answers the previous token with `ErrPrevious`; S3 must add a test that a replayed old refresh token revokes the grant.
  - After a restart inside the window, the previous token gets `invalid_grant` and does **not** revoke the grant.
  - Oversize or non-form bodies are refused.
- **S4:**
  - An expired, revoked, unknown or wrong-audience access token gets `401` with the challenge.
  - The static token is refused in `oauth` mode and accepted in `both`.
  - In `both`, after the static expiry, the static token gets `401 invalid_token` and a valid access token is still accepted.
  - `oauth` mode with no static token answers `401`, not `500`, without a token.
  - A revoke takes effect without a restart.
  - The token is never passed to the native harness.
- **S6** (UNVERIFIED until run): the consent from claude.ai; a refresh seen after one hour; a revoke seen by claude.ai; **what claude.ai shows when a refresh
  fails** (`invalid_grant`); and any lifetime it applies to the tokens.

DCR and CIMD are not in the plan; DESIGN-QUESTION 2 adds them as a slice if chosen.

## 8. What this does not do

No code, no new configuration key, no change of the token rules of ADR-019 or of `cirak token rotate`. It does not decide per-user identity (the principal stays
single). It does not serve Claude Code's loopback redirect (section 4 (B)). It does not verify the maintainer's claude.ai account options, nor any external IdP.

## 9. DESIGN-QUESTIONs for the maintainer (each with a recommendation)

**Decided (D75, maintainer, 2026-12-17): all the recommendations below.** (1) Option **(B)**, the built-in minimal OAuth, with (A) as the default mode and the rollback. (2) A **pre-registered client only**: no DCR, no CIMD. (3) The **pairing code** from `cirak oauth pair`, with the strength, cap, lockout and request binding of section 4 (B). (4) Access token 1 h; refresh token rotating, **30 days idle, 90 days absolute**. (5) **`auth.mode`** `bearer` (the default) then `both` then `oauth`, with the **section 5.1 boundary rules and the H3 contract change signed off**. (6) A **confidential client** with PKCE. (7) A **60 s** refresh grace. Slices S0 to S5 are built in order; **S6 is live evidence with the maintainer**. The questions and their reasons stay below as the record of what was decided.

1. **DESIGN-QUESTION 1: which option.** (A) bearer + `--valid-for` only; (B) built-in minimal OAuth; (C) an external IdP. **Recommendation: (B)**, the only one
   that removes the manual rotation without a second service; keep (A) as the default mode and the rollback.
2. **DESIGN-QUESTION 2: how claude.ai registers as a client.** A pre-registered client entered as "Your own OAuth client"; DCR; CIMD (the Bridge fetches
   Claude's client metadata document, an outbound fetch from the Bridge).
   - **Recommendation: pre-registered only:**
     - no public registration endpoint and no outbound fetch;
     - pre-registered is first in the spec's priority order;
     - DCR is optional in 2025-11-25 and deprecated in 2026-07-28.
   - Add CIMD later only if claude.ai stops offering a manual client.
   - Serving Claude Code (a loopback redirect on any port) is a separate, later question.
3. **DESIGN-QUESTION 3: how the operator approves the consent.** A one-time pairing code from `cirak oauth pair`; a password on the consent page; the console gate's
   identity (ADR-031). **Recommendation: the pairing code**, with the strength, cap, lockout and request binding of section 4 (B). Nothing reusable is typed into
   an internet-facing page, and it needs shell access as the Bridge user.
4. **DESIGN-QUESTION 4: lifetimes.** **Recommendation:** access token 1 h; refresh token rotating, with an idle limit of 30 days and an absolute limit of 90
   days, after which a new pairing code is needed.
   - That would be one human step per quarter, against one restart and re-add per month under (A), **if** claude.ai prompts a re-authorization when the refresh
     token ends.
   - Its behaviour on a failed refresh and any lifetime it applies are **UNVERIFIED** (section 2). S6 must observe them before the quarter figure is relied on.
5. **DESIGN-QUESTION 5: coexistence and the boundary.** **Recommendation:**
   - `auth.mode` with `bearer` as the default, `both` for the migration, and `oauth` as the target.
   - Sign off the mode-dependent boundary rules of section 5.1, and the H3 contract change they make.
   - The static token stays available as the rollback, and removing it is a later decision.
6. **DESIGN-QUESTION 6: confidential or public client.** **Recommendation: a confidential client** (claude.ai accepts a client secret for "Your own OAuth client";
   the secret is a file, never printed), with PKCE kept on top, so a stolen code is useless without both the verifier and the secret.
7. **DESIGN-QUESTION 7: the refresh grace window.** How long the immediately previous refresh token is still answered with the same new pair: none (strict
   re-use revocation, which revokes a legitimate client on a lost response); 60 s; or longer. **Recommendation: 60 s**:
   - it covers Claude's 30 s refresh timeout and one retry;
   - only the one previous token is admitted;
   - the replay lives in memory only;
   - anything older still revokes the grant.

## 10. As built

**S0 (task #1219, D75).** The slice table of section 7 is the ADR's own (the task text calls it section 8). What S0 built, and the choices it had to make where this record is silent:
- **`auth.mode`** (`CIRAK_AUTH_MODE`, a guarded key, default `bearer`; the key count of the schema is 79). `both` and `oauth` need remote mode and are refused in local mode; an unknown value is refused (`CIRAK_AUTH_MODE must be bearer, both or oauth`), never a silent default.
- **`bearer` is today's behaviour byte for byte:** `Remote.Check` runs the old code unchanged (`checkBearer`), the 401 challenge is the old one, a missing static token is the old `500`; a test pins each.
- **The boundary of `both` and `oauth`** (`checkOAuth`, section 5.1): TLS, exact `Host` and the `Origin` rule unchanged for every path; the admitted paths are exactly `/mcp`, `/.well-known/oauth-protected-resource`, `/.well-known/oauth-authorization-server`, `/authorize` and `/token`, matched on the exact decoded path **and** refused when the path had an unusual escape (`/%61uthorize`); a query is admitted **only on `GET /authorize`**, with the eight known parameters (`response_type`, `client_id`, `redirect_uri`, `code_challenge`, `code_challenge_method`, `resource`, `state`, `scope`), each once, no `;` separator, the whole query at most **4096 bytes** and each decoded value at most **2048 bytes** (the bounds are this slice's choice: the record said "size-bounded"). Everything else, a query on `/mcp`, `/token`, the consent POST or a document included, is `400`.
- **The expiry gate is per credential kind.** The boundary no longer refuses every request after the static token's expiry in `both` and `oauth`; `/mcp` refuses **the static token** with `401 invalid_token` once it lapsed (`both`), and the documents and the OAuth paths never depended on it. `oauth` starts with no `token.expires` and no static token (a given `token.expires` must still be RFC 3339); `both` and `bearer` need one as before.
- **`/mcp`:** the 401 challenge in `both` and `oauth` is `Bearer realm="cirak", resource_metadata="<origin>/.well-known/oauth-protected-resource"` (plus `error="invalid_token"` for a lapsed static token). `oauth` answers 401 to every `/mcp` request until S4 builds the access-token check, and **never 500**; the static token is refused there even if the process has one.
- **The two documents** (`security.ProtectedResourceMetadata`, `AuthorizationServerMetadata`; public, GET only, `application/json`, `Cache-Control: no-store`): the first holds `resource` (origin + `/mcp`) and `authorization_servers` (the origin) and nothing else; the second holds `issuer`, the two endpoints, `response_types_supported` `["code"]`, `grant_types_supported` `["authorization_code","refresh_token"]`, `code_challenge_methods_supported` exactly `["S256"]`, `token_endpoint_auth_methods_supported` `["client_secret_post","client_secret_basic"]` (a confidential client, D75; no `none`), `scopes_supported` `["offline_access"]` and `authorization_response_iss_parameter_supported` `true`. No registration, introspection, revocation or JWKS member is advertised: none is built. (The auth-method list and the scope list are this slice's reading of "a confidential client" and "including `offline_access`"; S3 enforces what S0 advertises.)
- **`/authorize` and `/token`** are admitted by the boundary; `/authorize` is built by S2 and `/token` by S3 (section 10).
- **The production mux (review #1230 P1, task #1239).** S0 first shipped with the server never reached: `main.go` mounted only the exact pattern `/mcp`, so in `both` and `oauth` the documents, `/authorize`, `/token` and the boundary's 400 for other paths never reached `Server.ServeHTTP` (the mux's own 404), while the 401 challenge named a metadata URL that 404ed. The tests had mounted the `Server` directly. `bridgeMux` (cmd/cirak) is now the one mux main serves: today's `/mcp`-only mux in `bearer` and in local mode, `"/"` in `both` and `oauth`. `"/"` is safe only because `Server.ServeHTTP` runs the OAuth dispatcher in those two modes alone (a test pins that guard); a test builds the mux with `bridgeMux` over the real server behind TLS, and another pins that `main.go` serves it. A request whose path the mux itself must clean (`//mcp`) is redirected by the mux before the boundary, as it was for `/mcp`.
- **Startup line:** in `oauth` the `remote token lifetime` line is not written (no static token has an expiry to report).
- **Open items the review raised, not decided here:** (a) the path-inserted form of the protected-resource document (`/.well-known/oauth-protected-resource/mcp`, RFC 9728 for a resource with a path) is refused by the boundary (400): the challenge carries `resource_metadata`, which MCP 2025-11-25 clients use first, so S6's live check must show whether claude.ai also probes the inserted form; admitting it would add a sixth path to section 5.1 and needs the maintainer's word. (b) `config check`, `connect` and `doctor` still assume a static token in `oauth` (`configcheck.go` "no token source", `connect.go` requires `token.expires`): S5's scope (the `bearer`, `both`, `oauth` migration), not S0's. **Closed by S5 (below).**
- **UNVERIFIED live:** that claude.ai accepts these documents (S6).

**S2, the pairing-code path (task #2013, D75; D137 and the console approval are NOT built, see the DESIGN-QUESTION below).** What S2 built, and where this record was silent:
- **`/authorize`** (GET and the consent POST) is served by `internal/mcp/authorize.go` only when the Bridge opened a store (`auth.mode` `both` or `oauth` and `auth.oauth_store`, `CIRAK_OAUTH_STORE`, a guarded absolute path, required in those modes: startup refuses without it). In `bearer` mode the boundary answers `400` as before and no store file is opened (a source pin keeps `oauthstore` imported only by the command line, the wiring and the two server files).
- **A request** is valid only with `response_type=code`, a known client, a `redirect_uri` equal byte for byte to one of the client's, `code_challenge_method=S256` with a 43-character base64url challenge, `resource` equal to this server's `<origin>/mcp`, and `scope` empty or `offline_access`. Anything else is a plain `400` page that echoes nothing and **never redirects** (an error redirect to an unverified client is the open redirect this avoids). A fourth waiting request is `503` with `Retry-After`; `/authorize` is `429` for GET **and** POST while locked.
- **`state`** is kept as received and returned byte for byte in the `303` to the callback with `code` and `iss`; a state that cannot sit in a redirect unchanged (a raw non-ASCII byte, `&`, `#`, a control character) refuses the request.
- **The pending requests, the pairing codes and the authorization codes are in the Bridge's memory** (`oauthstore.Authorizer`): a restart ends them (the client starts again). The authorization code (`cac_...`, 60 s, once, bound to client, redirect, resource, challenge and owner) is issued here and **spent by S3** (`TakeCode`).
- **`cirak oauth pair`** reaches the running Bridge over the **admin socket** (two new operations, `oauth_pending` and `oauth_pair`, listed by `hello` only when the Bridge serves authorization; `RequestID` is a new request field). `pair` lists the waiting requests with their fingerprints; `pair <fingerprint>` prints the code of that one request (an unknown or ambiguous fingerprint pairs nothing). The code is returned once to the socket's peer (the operator's uid, ADR-020 (b)) and is never logged; the audit line `oauth_pair` carries the request id only.
- **The consent form** carries `rid`, a per-request token (an HMAC over the request id and its challenge under a per-process key) and the code; the body is `application/x-www-form-urlencoded`, at most 1 KiB, each field once, nothing else. A wrong code shows the page again with one sentence; the third wrong try for a code (from any source) kills the request, counts toward the lockout and the same code is then refused. The page sends `frame-ancestors 'none'`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, `no-store` and no `form-action` (a browser applies it to the redirect that follows the POST).
- **Review #1999 P3-1 (fixed here):** `load` looks again (up to four times) when the file was replaced between the look and the open, instead of answering "not private" for a valid read; a file that is plainly not private is still refused at once.
- **FIX-2019 (review #2028, D143):** (1) the consent page is shown again after a wrong code **only for the request's own form token**: the request id is in the journal and in `cirak oauth pair`, so it is not a secret, and a caller that has the id and not the token gets the plain "refused" answer and spends no try of the operator's code (`Authorizer.Show(id, token)`). (2) A request nobody has paired lives **2 minutes** (`UnpairedLife`); pairing it gives it the ten (`RequestLife`, from its start), so an anonymous caller who fills the three slots holds them for two minutes, not ten. (3) `cirak oauth pair --drop <fingerprint>` (the admin operation `oauth_drop`, listed by `hello` with the other two) ends every waiting request with that fingerprint and its code at once; it is not a wrong try and counts toward no lockout. A rate limit on `/authorize` is **not** built: D143 leaves it to the live check (S6). (4) The logs and the audit name a request by its **first six characters**, never the whole id.
- **`ADR-031` is not amended in this slice** because the console route is not built: the amendment that would be needed is written as Amendment A3 (PROPOSED, not built) in ADR-031 section 14.

**DESIGN-QUESTION (D137: a fresh GitHub login on the console's Approve; for the maintainer).** The task asked to find out in the current oauth2-proxy documentation how a fresh login can be **proven** to the gate, not only requested, and to stop if it cannot. Read on 2026-12-26 (oauth2-proxy docs, configuration overview, alpha configuration, endpoints and GitHub provider pages, and GitHub's "Authorizing OAuth apps"; summaries by a read-only fetch agent, checked against the verbatim parts they quoted):
- `--prompt` is documented as an **OIDC** prompt, and the GitHub provider page does not mention `prompt`, `max_age` or any forced login; GitHub's own authorize page documents `prompt=select_account` (an account picker) and no parameter that forces credentials to be re-entered or that reports when the user last authenticated; `/oauth2/sign_out` "only removes oauth2-proxy's own cookies, i.e. the user is still logged in with the authentication provider and may automatically re-login". So a redirect to GitHub can be satisfied **silently** from GitHub's own session: a "fresh login" is requestable and not provable.
- The identity headers (`X-Auth-Request-User`, `-Email`, `-Groups`, `-Preferred-Username`) carry no time. The alpha configuration lists `created_at` and `expires_on` as injectable values, but the page does not define `created_at` (whose time, measured from what) and does not say it works with the GitHub provider, which issues no `id_token`; there is no `auth_time` or `iat`. `--cookie-refresh` is not stated to be supported for GitHub.
- **Conclusion: with the documented setup a fresh login cannot be proven to the gate**, so the console Approve of D137 (b) with M1 is **not built**, and neither is the dedicated socket (`console.oauth_socket`) nor the ADR-031 route. What is delivered is S0 (already on `main`) and the pairing-code path above. A session age (`created_at`) would bound how old the console session is, not whether the person just authenticated, and its meaning is UNVERIFIED.
- **Options for the maintainer:** (a) keep the pairing code only (what is built; nothing about the console changes); (b) console approval with a second factor that Cirak itself holds (a TOTP or a WebAuthn key checked by the Bridge on the approval, so a stolen cookie is not enough; this is M1 with a factor Cirak can verify, not a GitHub re-login); (c) console approval with a session-age bound read from `created_at` after a live check of what that header holds (M4; weaker than a re-login, and UNVERIFIED until run on the deployed stack). **Recommendation: (a) now; (b) if a console approval is wanted.** Nothing was changed in the deployed proxy and no live stack was contacted.

**S3, `/token` (task #2096, D75; still off until `auth.mode` is `both` or `oauth` and a store is open).** What S3 built, and the choices it made where this record is silent:
- **`POST /token`** (`internal/mcp/token.go`, the logic in `internal/oauthstore`: `Authorizer.ExchangeCode`, `Authorizer.RefreshToken`, `Store.Refresh`). One `application/x-www-form-urlencoded` body of at most 4 KiB, each name once, only the names of the grant (`grant_type`, `client_id`, `client_secret`, `resource` and, for `authorization_code`, `code`, `redirect_uri`, `code_verifier`; for `refresh_token`, `refresh_token`, `scope`); a query is refused by the boundary, a foreign `Origin` too. Answers are JSON with `Cache-Control: no-store` and `Pragma: no-cache`; a success has exactly `access_token`, `token_type` (`Bearer`), `expires_in` and `refresh_token`. A failure is an RFC 6749 error with a **fixed** description: `invalid_request` and `unsupported_grant_type` (400), `invalid_client` (401, with `WWW-Authenticate: Basic` only when Basic was used), `invalid_grant`, `invalid_target`, `invalid_scope` (400). Nothing of the request is echoed.
- **The client** authenticates with its secret in the body (`client_secret_post`) or in `Authorization: Basic` (the id and secret form-encoded before the base64, RFC 6749 2.3.1), never both; a `client_id` in the body must be the Basic client's. A request without a secret is `invalid_client`: there is no public client (DESIGN-QUESTION 6). The client is authenticated **before** the code is touched, so a stolen code is not spent by someone without the secret.
- **The code exchange:** the code is spent once (`TakeCode`) and must belong to this client, this `redirect_uri` byte for byte, this `resource` exactly and this PKCE verifier (S256 only, 43 to 128 characters of the unreserved set, compared in constant time). **`resource` is required** on the exchange (the MCP authorization pages ask the client to send it on both requests), so "only with its resource" has no default. The grant's owner is the owner of the consent (A1). A check that fails after the code was found leaves the code spent; a request that is malformed before that does not touch it. The grant limits (3 per owner, 64 in the store) are `invalid_grant`, closed text.
- **The refresh** is `Store.Refresh`, one atomic read-rotate-write under the grant's lock, bound to the authenticated client and, when the request names one, to the grant's resource (`invalid_target`; nothing is spent): the current token is spent and a new pair is made; **the immediately previous token inside the grace window (60 s, DESIGN-QUESTION 7) gets the same pair**, kept in memory only and dropped when the window ends, so a lost response and two concurrent refreshes both get one answer; **the previous token after the window, or any older one, revokes the whole grant** (`invalid_grant`, an audit line at warn level with the grant id; review #1990 P3-1). After a restart inside the window the replay is gone: the previous token is `invalid_grant` **without** a revocation and the current token still works. `scope`, when sent, must be `offline_access`.
- **What the store keeps to tell an older token:** the hashes of the last **8** retired refresh tokens of each grant (`retired_refresh`, new in the file, absent in an older one; the format version stays 1). A token older than eight rotations is `unknown`, not a theft: the grant is not revoked by it. The ids of a grant's tokens never leave the store.
- **The audit** (`oauth_token`): grant type, client id, grant id and a closed outcome (`issued`, `refreshed`, `replayed`, `refused`, `reuse_revoked`) or a closed reason (`client`, `request`, `code`, `client_binding`, `redirect`, `pkce`, `resource`, `limit`, `unknown`, `previous`, `revoked`, `expired`, ...). No secret, code, token, verifier, redirect or resource is written, and the client id of a failed authentication is not.
- **Limits stated, not built:** (1) **no rate limit** on `/token` beyond the body bound and the boundary (the client secret is 256 bits; a flood costs a store read per request, not a guess): a limit that cannot lock the real client out is a choice for the record; (2) a code presented a second time does **not** revoke the grant it already made (RFC 6749 4.1.2 says SHOULD; the code is gone and the grant is only revoked by the operator); (3) the access token's use at `/mcp` is S4, so a token issued here is not yet accepted there; (4) the live behaviour of claude.ai on a failed refresh is S6 and stays UNVERIFIED.

**S4, the resource check and the expiry gate (task #2190, D75; off unless `auth.mode` is `both` or `oauth` and a store is open).** What S4 built, and the choices it made where this record is silent:
- **`/mcp` takes an access token of the store** (`Server.authenticateOAuth`, `Store.Lookup`): one `Authorization: Bearer` header; in `both` the static token first (constant-time; refused with `401 invalid_token` once it lapsed, which stops only it), otherwise a value with the `cat_` prefix is looked up. It is accepted only when its grant is live (not revoked, not past its idle or absolute end), the token itself is unexpired, and the grant's `resource` equals this server's `<origin>/mcp` (a grant for another resource is refused: audience). Every refusal of an access token is `401` with `error="invalid_token"` and the `resource_metadata` challenge; no credential, a value that is not an access token, or a second header gets the plain challenge as in S0. In `oauth` the static token is never accepted, even if the process holds one, and an empty one is not an error (`401`, never `500`); in `both` an empty one is still the `500` of S0. `bearer` runs the old block unchanged: `testdata/bearer_mode.golden` records ten answers of the code BEFORE S4 and the test compares byte for byte.
- **A revoke needs no restart.** `Lookup` stats the file on every request and re-reads it when it changed (the command line's revoke, a deleted file is an empty store). **New in S4:** the store publishes an immutable copy of its committed data after every load and commit (`Store.view`), and `Lookup` answers from it without taking the write lock (the one S1 held over a rotation's disk write); it takes the lock only to re-read a changed file, and then only with `TryLock`: while a write of this very process is in flight the published state answers, so a revoke by the command line is seen on the first request after that write. A file that is not a regular file, not `0600` or not the Bridge's own is `ErrNotPrivate` at every request (before S4 a chmod after the load was not seen), a store that cannot be read is `503` with `Retry-After`, never an acceptance.
- **The credential goes no further.** The `Authorization` header is deleted from the request after authentication, so the protocol layer, the tool handlers and the native harness never hold it (a test hook sees the request as it is passed on). The audit line (`remote authentication`) carries the configured principal (which is the grant's owner, section 4: `openOAuth` lists that one owner), `grant` (the id) and a closed `reason` (`audience`, `revoked`, `expired`, `unknown`, `store`); a revoked grant keeps no access token, so its token is `unknown`.
- **Not built:** a request does not move the grant's `last_used` or idle expiry (the read path never writes; idle expiry follows the refresh); no rate limit on `/mcp` guesses beyond the constant-time compare of a 256-bit token; `config check`, `connect` and `doctor` for `oauth` are S5's; the live behaviour of claude.ai is S6 (UNVERIFIED).

**S5, the commands and what the checks say (task #2225, D75; rc.26).** S5 adds no endpoint and changes no byte of `bearer` mode. What it built, and the choices it made where this record is silent:
- **`cirak oauth list` and `revoke` were built by S1 (A1 section 1); S5 completes them.** `list` prints, per grant: id, owner, client, `created`, `last_used`, `idle_ends`, `ends` and `live`, `expired` or `revoked` (expired = past the idle or the absolute end and not revoked). **Never a token, a hash or a secret** (a test finds the stored hashes in the file and looks for each of them, and for every clear value, in the output). `revoke <id>` says what it ended (`revoked <id> owner=.. client=..`), says `already revoked <id>` the second time (exit 0), and an unknown id is exit 1. A running Bridge refuses the grant's tokens on its next request, as S4 built it (the test opens the store the way the Bridge does and looks up the access token before and after).
- **`oauthstore.Summary`** (new, read-only, no id and no text in it): counts of clients, live, expired and revoked grants, `Locked`, and the earliest end of a live grant. It is what `config check` and `doctor` may say of the store.
- **`config check` and `doctor` in `both` and `oauth`.** In `bearer` they print **the same bytes as before** (a golden file made by the code before S5 pins the check; the doctor's lines are pinned by test). In the other modes, after the ingress line: (1) `auth.mode=<mode>` with what `/mcp` takes; (2) in `oauth`, `token: not used` instead of the "no token source" UNVERIFIED (nothing is read), and **one warning if a static token is still configured** (`token.file`, `token.credential` or `CIRAK_TOKEN`; named, never read, never refused, because `oauth` ignores it: ADR section 6 step 3); (3) `auth.oauth_store` unset or relative is **REFUSED** (the Bridge refuses to start); (4) the store's **privacy** is looked at without opening it (the directory a real directory of the service user and not writable by others, the file a regular file of the service user with mode `0600`, no link): a store the start refuses (a directory or file that is not private, a broken file, a grant of an owner `server.principal` does not name, a directory that is missing) is **REFUSED** (exit 2, the CHECK-25 rule: what the start refuses, `config check` refuses; reviews #2230 and #2233 corrected the first build, which warned and gave the wrong reason): the sentence is "the Bridge does not start (and a running one answers 503)"; no file yet is a warning that names `cirak oauth client` (the Bridge starts with an empty store); (5) only as the service user, the store is opened (`ErrNoOwner`: a grant belongs to an owner `server.principal` does not name is a warning) and counted: `oauth store: N client(s), N live grant(s)`, the expired and revoked counts, the date the next grant ends; a **locked `/authorize`** is a warning with the `unlock` command; in `oauth` **no client** and **no live grant** are warnings (nobody can pair, or nothing can reach `/mcp`), in `both` they are facts (the static token works). Run by another user the check says the contents are not read (UNVERIFIED), never a clean result. The doctor's token deadline says `not used` in `oauth`, and in `both` says a rotation stops only the static token; a quick-tunnel origin gets a warning in `both` and `oauth` (a grant is bound to the origin).
- **`cirak connect`.** In `oauth` the values screen has the URL and one `Auth:` line (OAuth, "Your own OAuth client", the id and secret of `cirak oauth client`) and **no `Header:` and no `Token:` line**; in `both` the old three lines and one `Or OAuth` line; `bearer` is unchanged. **`connect --tunnel` is refused in `oauth`** (the address changes at every start and every grant is bound to it) and carries a sentence in `both`.
- **The migration** `bearer` to `both` to `oauth` and back, one command per step, is `docs/deploy/OAUTH.md`; the live check (S6) is **written, not run**: `docs/runbooks/ADR-039-S6-live-check.md`.
- **The console's view is NOT built.** A1 places a Connections page in the console together with the console approval (A1 section 2, DQ-A1-1, the maintainer's, undecided; D137 not built). A page that only lists would be a new surface of the console for a decision not taken (DESIGN-QUESTION in the report of task #2225).
- **Not built:** a `revoke --all`, config-derived `--store` and `--owner` for the file commands (they stay flags), and a rate limit; none was asked.

## 11. Consequences and limitations of this record

- The capabilities in section 2 are what the official pages said on 2026-12-16; claude.ai's connector settings change, and S6 must re-read them before any build.
- The `client_credentials` statement is confirmed on 2026-12-16; nothing in (B) depends on it.
- claude.ai's behaviour on a failed refresh and the token lifetimes it applies are UNVERIFIED (section 2; S6).
- The Claude Code page was read in summary form; its flag names are not relied on.
- The 2026-07-28 revision was read on three pages (authorization, client registration, security considerations); (B) targets 2025-11-25, which Claude follows.
- (B) is security-critical code on a public surface. It needs the mandatory security review on every slice, and a live acceptance (S6) before `oauth` can be the
  recommended mode.
- The connector keeps the bearer header (`auth.mode` `bearer`, the default) until S1 to S5 are built and the maintainer moves it to `both` and then `oauth`; D72 item 4 (`--valid-for`) is the improvement in force meanwhile.
