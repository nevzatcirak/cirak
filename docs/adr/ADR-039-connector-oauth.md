# ADR-039: OAuth for the claude.ai connector

Date: 2026-12-16. Status: **PROPOSED** (D72 item 5: "write an ADR (ADR-039) evaluating OAuth for the claude.ai connector so rotation is no longer manual;
proposal only, no implementation", issue #117). This record writes no code and changes no default. It takes up ADR-019 option (3), which ADR-019 kept as "the
long-term option" that "needs its own ADR and security review". Task #1204.

Preserves ADR-010 (single writer), ADR-019 option (2) as decided, the single configured principal of the H3 remote HTTP contract, and the remote boundary
(`internal/security/remote.go`). Amends nothing until the maintainer answers section 9.

## 1. Problem

The claude.ai custom connector authenticates to the Bridge with **one static bearer token** in a request header. Rotating it is manual and costs three things:

1. **A new secret and a Bridge restart.** `cirak token rotate` writes a fresh token to a new `0600` file and points the configuration at it with a `token.expires` of at
   most 168 h; "It takes effect at the next Bridge restart (ADR-019) and the connector must be added again" (`cmd/cirak/token.go:26-28`). The token and its expiry are
   read once at startup (ADR-019 section 1; the expiry is enforced on every request, `internal/security/remote.go:128-129`). A restart resets the memory-only
   registries (the idempotency registry and the hourly counter, `docs/CONTRACTS.md:1475`), so each rotation is also an ADR-010 writer restart.
2. **Removing and re-adding the connector.** A request-header value cannot be edited in place (ADR-019 section 2; `docs/H3_CONNECTOR_GUIDE.md:172`).
3. **A hard calendar.** The expiry is bounded by `limits.token_max_lifetime` (default `24h`, ceiling `720h`; `internal/config/schema.go:144`,
   `internal/security/remote.go:27-29`). D72 item 4 (`cirak token rotate --valid-for <dur>`, task #1203, PR #1207 open at the time of writing) lets the operator
   pick up to that ceiling: rotation becomes rarer, **not** automatic. At the expiry every request, the right token included, gets `401 invalid_token`
   (`internal/security/remote.go:128-129`).

The authentication itself is a constant-time compare of exactly one `Authorization: Bearer` header (`internal/mcp/server.go:438-442`) after the boundary check
(`internal/mcp/server.go:429`). The contract says so: "This is fixed-header auth, not OAuth" (`docs/CONTRACTS.md:182`).

## 2. Verified facts (official sources, retrieved 2026-12-16 through a read-only fetch; the output was treated as data)

**claude.ai custom connectors.** Sources: the help center article "Getting started with custom connectors using remote MCP"
(https://support.claude.com/en/articles/11175166-getting-started-with-custom-connectors-using-remote-mcp), "Authentication for connectors"
(https://claude.com/docs/connectors/building/authentication) and "Building connectors" (https://claude.com/docs/connectors/building). The help center article
https://support.claude.com/en/articles/11503834-building-custom-connectors-via-remote-mcp-servers answered **404** and was not used.
- **Three sign-in options:** "OAuth", "API key" or "No sign-in" (help center). The static credential is a header: "Authorization: Bearer" (Claude adds `Bearer`)
  or a "Custom header" (non-standard header names need approval). The authentication page lists `static_headers` on Free, Pro, Max, Ultra, Team and
  Enterprise, and `none` as "Supported by default". *Change since ADR-019:* ADR-019 (2026-11-06) read request headers as "a limited set of organizations"; the
  pages read today list the static header for every plan. Whether the maintainer's account shows it was **not** checked.
- **OAuth client registration:** "Automatic registration (DCR)", "Claude's OAuth client (CIMD)" and "Your own OAuth client" (the client ID, and the client secret
  if the server issued one) (help center).
- **Flow:** PKCE with `code_challenge_method=S256` on every authorization request; callback `https://claude.ai/api/mcp/auth_callback` (authentication page).
- **Spec revisions:** "Claude follows the 2025-03-26, 2025-06-18, and 2025-11-25 authorization specifications" (building page).
- **Refresh:** "Claude refreshes tokens reactively on a `401` response, and proactively up to five minutes before the stored expiry"; it "appends
  `offline_access` when your authorization server metadata lists it in `scopes_supported`"; refresh requests wait up to 30 s, discovery and token requests 10 s
  (authentication page).
- **Egress:** the connection comes from Anthropic's cloud, not the user's device; a private or VPN-only server "won't connect"; the URL must be on port 443; the
  IP list is https://platform.claude.com/docs/en/api/ip-addresses (help center).
- **Not re-verified today:** ADR-019 recorded "A machine-to-machine `client_credentials` grant isn't supported". The fetch of 2026-12-16 did not look for it,
  so this record treats it as **UNVERIFIED** and assumes a human sign-in at least once (as ADR-019 did).

**MCP authorization specification.** Newest revision found: **2025-11-25**
(https://modelcontextprotocol.io/specification/2025-11-25/basic/authorization); the "latest" alias was not fetched. Compared with 2025-06-18
(https://modelcontextprotocol.io/specification/2025-06-18/basic/authorization):
- "Authorization servers **MUST** implement OAuth 2.1"; "MCP clients **MUST** implement PKCE" (2025-11-25 adds that a client refuses when
  `code_challenge_methods_supported` is absent).
- "MCP servers **MUST** implement OAuth 2.0 Protected Resource Metadata" (RFC 9728); the 401 carries `WWW-Authenticate` (2025-11-25 also allows the well-known
  URI alone).
- Authorization servers "**MUST** provide at least one of" RFC 8414 metadata or OpenID Connect Discovery 1.0 (2025-11-25).
- **Dynamic Client Registration is no longer required:** 2025-06-18 "**SHOULD** support"; 2025-11-25 "**MAY** support", "included for backwards
  compatibility"; Client ID Metadata Documents "**SHOULD** support"; clients "**SHOULD** support an option for static client credentials" (pre-registration).
  *The task text names DCR "as the MCP spec requires"; at 2025-11-25 it is optional, and this record says so instead of building it as a requirement.*
- "MCP clients **MUST** implement Resource Indicators" (RFC 8707); servers "**MUST** validate that access tokens were issued specifically for them"; "The MCP
  server **MUST NOT** pass through the token it received".
- The authorization server "may be hosted with the resource server or a separate entity".

## 3. Constraints of this deployment

- **One operator, one principal.** The Bridge serves one configured principal with an immutable ACL (`server.principal`, `internal/config/schema.go:67`; the H3
  contract). OAuth here is **not** per-user identity: a grant authorizes the one principal, and the audit gains a grant ID, never a second identity.
- **The boundary admits one path.** `Remote.Check` refuses every path but `/mcp` and any query string (`internal/security/remote.go:126`). Every OAuth endpoint
  is a new public path through it.
- **Reachable from Anthropic's cloud only in practice.** The endpoint is public HTTPS on 443 (section 2), today behind the operator's own TLS (the Bridge's TLS or
  the reviewed proxy examples, `docs/H3_CONNECTOR_GUIDE.md:102-110`). The OAuth consent page is opened by the operator's **browser**, so `/authorize` must work
  from a browser (an `Origin` that is not the configured origin, a redirect to `claude.ai`).
- **No new long-lived daemon by default** (ADR-023 / ADR-029 posture: one binary, user services). An external identity provider is a second service to run,
  patch and back up.
- **Restarts are expensive** (ADR-010 / section 1): the point of OAuth here is rotation **without** a restart.

## 4. Options

### (A) Keep the bearer header, with `--valid-for` (D72 item 4)

The operator chooses the lifetime up to `720h` (`limits.token_max_lifetime`); `cirak doctor` warns from 5 days before the expiry (D72 item 4). Cost: a restart and a
connector re-add at least every 30 days; the leak window is the chosen lifetime; revocation is a restart with a new token. Effort: already in flight (#1203).
**Does not meet D72 item 5's goal** ("rotation is no longer manual"); it is the fallback and the migration source.

### (B) A minimal OAuth 2.1 authorization server inside the Bridge

The Bridge becomes its own authorization server and resource server, for one client and one principal:
- **Metadata:** `/.well-known/oauth-protected-resource` (RFC 9728: `resource` = the public origin + `/mcp`, `authorization_servers` = the public origin) and
  `/.well-known/oauth-authorization-server` (RFC 8414: `authorization_endpoint`, `token_endpoint`, `code_challenge_methods_supported: ["S256"]`,
  `grant_types_supported: ["authorization_code", "refresh_token"]`, `token_endpoint_auth_methods_supported`, `scopes_supported` including `offline_access`).
  The `401` of `/mcp` carries `WWW-Authenticate: Bearer resource_metadata="…"`.
- **Client:** **pre-registered** ("Your own OAuth client", section 2): `cirak oauth client` prints a client ID (and, if chosen, a secret written to a `0600` file,
  never printed) that the operator pastes into claude.ai once. The only admitted `redirect_uri` is `https://claude.ai/api/mcp/auth_callback`, byte for byte. No
  DCR endpoint and no CIMD fetch unless DESIGN-QUESTION 2 says otherwise.
- **Consent (who may approve):** `/authorize` shows one page that asks for a **one-time pairing code** printed on the host by `cirak oauth pair` (single use, 10
  minutes, never logged). Nobody without shell access to the Bridge user can complete a sign-in, so a claude.ai organization member cannot connect on their own.
- **Tokens:** authorization code single use, about 60 s, bound to the PKCE S256 challenge, the client and the redirect URI. The access token is opaque and
  random, about 1 h, with its audience bound to the resource (RFC 8707 `resource`). The refresh token is opaque and **rotated on every use**, and re-use of a spent
  one revokes the whole grant. Only hashes are stored, in a `0600` file under the state directory, so grants survive a restart. **No restart and no re-add for
  rotation:** Claude refreshes by itself (section 2).
- **Resource check:** `/mcp` accepts an access token that is known, unexpired, unrevoked and has the right audience. The store is read per request (or through a
  short cache), so `cirak oauth revoke` takes effect without a restart.
- **Effort:** large and security-critical (a new public surface, a consent page, a token store), but bounded: one client, one principal, two grant types, no
  OpenID Connect, no user database.

### (C) An external identity provider in front (for example Keycloak)

A separate authorization server (Keycloak or another IdP) issues JWT access tokens, and the Bridge becomes a resource server only. It serves RFC 9728 metadata
pointing at the IdP and validates the issuer, audience, expiry and signature against the IdP's JWKS. The spec allows the split (section 2). Cost: a second
service with its own database, upgrades, TLS and backups on a single-user host; a JWKS fetch path and key rotation in the Bridge; the operator's IdP login on the
internet. Whether a given IdP's DCR or CIMD support matches what claude.ai sends was **not** verified here and would be an acceptance step. Effort: medium in the
Bridge, large in operations.

## 5. Threat model deltas (against today's bearer header)

| | (A) bearer + `--valid-for` | (B) built-in OAuth | (C) external IdP |
|---|---|---|---|
| Leak window of a stolen credential | up to the chosen lifetime (≤ 720 h) | access token ≈ 1 h; refresh token rotating, single use, revocable | access token per the IdP (minutes); refresh per the IdP |
| Revocation | restart with a new token, re-add the connector | `cirak oauth revoke`, no restart | at the IdP; the Bridge sees it at the access token's expiry (unless it introspects) |
| Public surface | `/mcp` | `/mcp`, two metadata documents, `/authorize`, `/token` | `/mcp` and one metadata document on the Bridge, plus the whole IdP |
| New attack classes | none | consent CSRF; code interception (PKCE S256 required); open redirect (one exact `redirect_uri`); refresh-token theft (rotation and re-use detection); brute force of the pairing code (single use, short, rate-limited); flooding of `/token` and `/authorize` (size and rate limits) | the same at the IdP, plus JWT validation errors (`alg`, `aud`, `iss`) and JWKS fetch failures in the Bridge |
| Secrets at rest | the token file (`0600`) | hashes of codes and tokens; the client secret only if a confidential client is chosen | the IdP's signing keys and user store |
| Audit | principal and outcome | plus grant ID, client ID and refresh/re-use events (never a token or a hash of one in logs) | the IdP's logs plus the Bridge's audience/issuer outcomes |
| Restarts for rotation | one per period, an ADR-010 writer restart each | none | none |

What no option changes: the native harness stays on loopback, the single principal and its ACL, no token in URLs or logs, `Cache-Control: no-store` on every
answer of the boundary (`internal/security/remote.go:116`), and the token-passthrough ban (the Bridge never forwards the client's token to OpenCode or Claude).

## 6. Migration (if B is chosen)

1. Ship (B) behind a new key `auth.mode` = `bearer` (the default, today's behaviour) | `oauth` | `both`. With `both`, `/mcp` accepts the static token **or** a
   valid access token, so the operator can add the OAuth connector beside the header connector and remove the header connector afterwards.
2. `cirak oauth client` and `cirak oauth pair`; add the connector in claude.ai with "Your own OAuth client"; complete the consent with the pairing code.
3. After one week of refreshes seen in the audit, set `auth.mode=oauth` and remove the token file; `cirak doctor` then warns about a leftover `token.file`.
4. **Rollback:** `auth.mode=bearer`, `cirak token rotate`, re-add the header connector (today's procedure). The grant store is left in place and ignored.

## 7. Sliced plan with RED tests (only after the maintainer chooses B)

| Slice | What | RED tests first |
|---|---|---|
| S0 | `auth.mode` key (`bearer` default) and the two metadata documents; the `/mcp` `401` names `resource_metadata` | `bearer` mode serves no new path (404) and behaves byte for byte as today; `oauth` mode serves both documents with `resource` equal to the configured origin + `/mcp` and `code_challenge_methods_supported` exactly `["S256"]`; a query string or a second `Host` is still refused at the boundary |
| S1 | Grant store (hashes only, `0600`, atomic replace) and `cirak oauth client` / `cirak oauth pair` | no token, code or pairing code appears in stdout, logs or the store in clear; a store that is not `0600` or not owned by the service user refuses startup; a pairing code works once and expires after 10 min |
| S2 | `/authorize` with the consent page | refuses a `redirect_uri` that differs by one byte, a missing or `plain` PKCE method, an unknown client, a missing `resource` or one that is not this server; a wrong pairing code refuses without telling which part was wrong; the page carries anti-CSRF state and `frame-ancestors 'none'` |
| S3 | `/token`: code exchange and refresh rotation | a code works once and only with its verifier; a refresh token works once; re-use of a spent refresh token revokes the grant (the next access token is refused); a token with another audience is not issued; oversize or non-form bodies are refused |
| S4 | `/mcp` resource check | an expired, revoked, unknown or wrong-audience access token gets `401` with the challenge; the static token is refused in `oauth` mode and accepted in `both`; a revoke takes effect without a restart; the token is never passed to the native harness |
| S5 | `cirak oauth revoke` / `list`, doctor lines | list shows grant IDs and times only; doctor warns on a leftover token file in `oauth` mode and on a grant store that is not private |
| S6 | Live check runbook (evidence only) | — (UNVERIFIED until run: the consent from claude.ai, a refresh seen after one hour, a revoke seen by claude.ai) |

DCR and CIMD are not in the plan; DESIGN-QUESTION 2 adds them as a slice if chosen.

## 8. What this does not do

No code, no new configuration key, no change of the token rules of ADR-019 or of `cirak token rotate`. It does not decide per-user identity (the principal stays
single). It does not verify the maintainer's claude.ai account options, nor any external IdP.

## 9. DESIGN-QUESTIONs for the maintainer (each with a recommendation)

1. **DESIGN-QUESTION 1: which option.** (A) bearer + `--valid-for` only; (B) built-in minimal OAuth; (C) an external IdP. **Recommendation: (B)**, the only one
   that removes the manual rotation without a second service; keep (A) as the default mode and the rollback.
2. **DESIGN-QUESTION 2: how claude.ai registers as a client.** A pre-registered client entered as "Your own OAuth client"; DCR; CIMD (the Bridge fetches
   Claude's client metadata document, an outbound fetch from the Bridge). **Recommendation: pre-registered only** (no public registration endpoint, no outbound
   fetch; the 2025-11-25 spec makes DCR optional and asks clients to support static credentials); add CIMD later only if claude.ai stops offering a manual client.
3. **DESIGN-QUESTION 3: how the operator approves the consent.** A one-time pairing code from `cirak oauth pair`; a password on the consent page; the console gate's
   identity (ADR-031). **Recommendation: the pairing code** (nothing reusable is typed into an internet-facing page, and it needs shell access as the Bridge user).
4. **DESIGN-QUESTION 4: lifetimes.** **Recommendation:** access token 1 h; refresh token rotating, with an idle limit of 30 days and an absolute limit of 90
   days, after which a new pairing code is needed. That is one human step per quarter, against one restart and re-add per month under (A).
5. **DESIGN-QUESTION 5: coexistence.** **Recommendation:** `auth.mode` with `bearer` as the default, `both` for the migration, `oauth` as the target; the static
   token stays available as the rollback, and removing it is a later decision.
6. **DESIGN-QUESTION 6: confidential or public client.** **Recommendation: a confidential client** (claude.ai accepts a client secret for "Your own OAuth client";
   the secret is a file, never printed), with PKCE kept on top, so a stolen code is useless without both the verifier and the secret.

## 10. Consequences and limitations of this record

- The capabilities in section 2 are what the official pages said on 2026-12-16; claude.ai's connector settings change, and S6 must re-read them before any build.
- The `client_credentials` statement is carried from ADR-019 and was not re-verified; nothing in (B) depends on it.
- (B) is security-critical code on a public surface; it needs the mandatory security review on every slice and a live acceptance (S6) before `oauth` can be the
  recommended mode.
- Until the maintainer answers section 9, the connector keeps the bearer header, and D72 item 4 (`--valid-for`) is the improvement in force.
