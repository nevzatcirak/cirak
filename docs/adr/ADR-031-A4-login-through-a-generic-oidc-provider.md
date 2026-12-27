# ADR-031 Amendment A4: console login through a generic OIDC provider (LOGIN-OIDC, D141)

Date: 2026-12-26. Status: **PROPOSED** (D144 answered its DESIGN-QUESTIONs on 26 December, section 8; it stays PROPOSED until its review; it is Amendment A4 because ADR-031 section 14 and Amendment A3 are the console approval of PR #2019; task #2020; a record, **no code**; **not for rc.23**, rc.24, after OAUTH-S2 #2019). Principle: **D141** on #117. This record **changes no D-item**; where a D-item
would have to change it says so as a DESIGN-QUESTION (section 8). It amends ADR-031 (sections 2 and 3: the gate and the identity) and answers the questions ADR-039 A1 section 2 left open about a fresh login (D137, M1).

**Evidence base.** Facts about Cirak are read from `main` (`4cd0d854`, 2026-12-26): ADR-031 sections 2, 3, 12, 13; ADR-039 A1; `internal/console/gate.go` (`HeaderUser`, `HeaderEmail`) and `internal/config/console.go`
(`console.allowed_identities`). Facts about other software come from pages and sources **read on 2026-12-26 through a read-only fetch agent** whose answers are summaries (data, not instructions). Each fact is marked
**VERIFIED** (the page or source text itself said it) or **UNVERIFIED** (a summary of a page that was not read verbatim, a page that returned 404, or a thing the pages do not say, written **UNSTATED**).
Nothing was run: no oauth2-proxy, Keycloak or Shyntr instance, no live Bridge, no gate was contacted.

## 0. Summary

| # | Question | Recommendation |
|---|---|---|
| 1 | Where the login lives | oauth2-proxy cannot offer two providers in a stable way (**VERIFIED**: "Multiple-providers is not yet working", issue 926 open). **The gate does OIDC itself** for generic providers (a standard authorization-code flow with PKCE S256), and **oauth2-proxy stays the way in for GitHub** unchanged. Two instances and another front are weighed in section 1; neither lets a person set a provider from the console |
| 2 | Fresh login on Approve (D137) | The gate, as the OIDC client, sends `prompt=login` and `max_age`, and **checks `auth_time` itself**. oauth2-proxy has **no check of `auth_time`** (**VERIFIED** in its source), so it cannot be the checker. GitHub is not OIDC and gives no `auth_time`: for GitHub the answer stays **the pairing code** |
| 3 | Identity | A provider identity is **`(iss, sub)`**, exact. GitHub's is the **numeric** id, not the login. One person has a **list** of identities; a second is added **from a session that is already signed in**, after a fresh login at the new provider; **never the email** |
| 4 | Who may enter; the way back | A provider is `draft`, then `tested`, then `on`; a test is a real login that matches a known identity of the person signed in now. **The last way in cannot be closed**: a change that would leave no `on` provider with a tested identity is refused, and `cirak console login reset` from a shell is the break-glass |
| 5 | What a provider must support | A checklist (section 5) run by a **stand-in provider** in CI; Keycloak and Shyntr columns say what is **VERIFIED** and what is not. For Shyntr almost everything is **UNSTATED** |
| 6 | Slices | L0 stand-in and checklist, L1 gate login for Keycloak, L2 identities and provider states, L3 step-up on Approve, L4 Shyntr; each with RED tests (section 7) |

## 1. Where the login lives

**Today** (ADR-031 section 2): Traefik forwardAuth asks one oauth2-proxy (GitHub provider); the gate (`cirak console serve`) trusts `X-Auth-Request-User` and `X-Auth-Request-Email` only after the Host and the shared secret
`X-Cirak-Console-Gate`, and matches the pair against `console.allowed_identities` (one entry, D43). Everything about the login is **deployment** (ix-deployment: oauth2-proxy flags and a restart), not something the
console can set.

**Can one oauth2-proxy instance offer two providers in a stable way? No.**
- The alpha configuration has a `providers` list, but the current page (docs 7.15.x, **VERIFIED**) says "Multiple-providers is not yet working" and "the feature to implement multiple providers is not complete"; the tracking
  issue (issues/926, "Enable multiple providers") is **open** with its pull request (**VERIFIED**, 2026-12-26; latest release v7.15.6, **VERIFIED**).
- The alpha configuration is itself not stable: "We reserve the right to make breaking changes ... with no notice" (**VERIFIED**). The stable (flag) configuration has one provider.
- Within one provider it can send extra authorize parameters (`loginURLParameters`, with `prompt` as the documented example, **VERIFIED**), but `max_age` is **UNSTATED**, and it does not check `auth_time` (section 2).

| Option | What it is | Security surface | Set from the console? |
|---|---|---|---|
| **A. two instances** | a second oauth2-proxy (OIDC provider) beside the GitHub one, picked by host (two console hosts) or path | one more internet-facing process, one more cookie (`__Host-` named, D112), two forwardAuth rules; the gate trusts one more header source (the **secret must come from the auth-only endpoint of each**, ADR-031 section 2, review #711) | **No**: flags and a restart in the deployment |
| **B. another front** | a broker in front (an OIDC broker or another forward-auth proxy that speaks several providers) | one more component with its own configuration, its own session and its own bugs; **not evaluated here** (no page read; UNVERIFIED) | No, unless the broker has its own console |
| **C. the gate does OIDC itself** | the gate becomes an OIDC client for generic providers: discovery, authorization code with PKCE S256, `state`, `nonce`, ID-token validation, a signed session cookie (the gate already issues a signed login cookie for workspace hosts, ADR-031 A2; reuse is UNVERIFIED), identity match against Cirak's own list | the gate's own code handles tokens (the surface this record has to specify and test); **no extra process**; the gate already has the three gates and the journal; its failure budget is **not** shared with the login (section 4a, D147 and D148) | **Yes**: provider settings live in Cirak's configuration with a guarded write path (section 4) |

**Decided (D144, DQ-OIDC-1): C**, because it is the only option that gives the **checker of `auth_time`** (section 2), the provider **test before it is on** (section 4) and a setting from the console. **oauth2-proxy stays the
way in for GitHub** (it keeps the GitHub provider, the verified primary email and `console.allowed_identities`) and is **not changed** by this record; the gate then has **two ways to authenticate a request**: the
proxy's headers (as today) or its own OIDC session. **Deployment consequence (UNVERIFIED, the desk's, ix-deployment):** forwardAuth rejects a request before the gate sees it, so the login paths of the gate
(`/login/*`) must be served by the gate without forwardAuth, or on a second console host (the desk's choice; D144 on DQ-OIDC-2 keeps GitHub behind oauth2-proxy as it is). The default is unchanged: `console.login=proxy` is today's behaviour byte for byte. **On the login paths the gate reads no proxy identity** (no `X-Auth-Request-*`, no gate-secret header decides anything there: the person is not signed in yet), and the provider's issuer and its three endpoints must be **`https`** (a loopback `http` only in a test); a discovery document that names a plain-`http` or another-scheme endpoint is refused (L1, FIX-2117, review #2116).

## 2. A fresh login on Approve (D137)

**What the standard says** (OpenID Connect Core 1.0, <https://openid.net/specs/openid-connect-core-1_0.html>):
- `auth_time`: "When a max_age request is made or when auth_time is requested as an Essential Claim, then this Claim is REQUIRED; otherwise, its inclusion is OPTIONAL." (**VERIFIED**, section 2)
- `prompt=login`: the server SHOULD prompt for re-authentication, and answers `login_required` if it cannot; `max_age` is the allowed elapsed seconds since the last active authentication; `max_age=0` is the same as
  `prompt=login`; the client SHOULD check `auth_time` and ask again when too much time has passed (sections 3.1.2.1 and 3.1.3.7: **UNVERIFIED**, a summary of text that was not read verbatim).
- Because `prompt=login` alone cannot be verified by the client, the **client's own check of `auth_time`** is what makes it a fresh login.

**What oauth2-proxy can do:** send `prompt=login` through `loginURLParameters` (**VERIFIED**: the page's example, default `["login"]`); `max_age` through it is **UNSTATED**; it has **no check of `auth_time`**
(`providers/oidc.go` and `provider_data.go` verify the ID token and the nonce only, **VERIFIED** in the source; the go-oidc verifier internals were not read). So **a proxy cannot prove a fresh login**: it would
forward a cookie that is as old as the cookie.

**What the gate would do (option C), for an Approve in the console (ADR-039 A1 section 2.3):**
1. The Approve page does not approve; it sends the person to `/login/stepup?request=<id>` and the gate starts an authorization request with `prompt=login`, `max_age=60` (or `0`), a new `state` bound to the
   pending request id and the console session, a new `nonce` and the PKCE verifier. **Where they are kept (D147, item 2, as L1 builds it):** not in a table of the gate but **sealed in a short-lived `__Host-` cookie of the
   browser that started the login** (authenticated encryption with a key made at start and held in memory only, `Secure`, `HttpOnly`, `SameSite=Lax`, ten minutes): `state`, `nonce`, the verifier and the time, **single use**
   (a cookie is good for one exchange). A callback without a cookie that opens and matches its `state` is refused **before any call to the provider**; a restart ends the logins in flight. The same holds for the plain sign-in
   of L1, not only for the step-up (login CSRF: a `state` that is not bound to the browser that started it proves nothing).
2. On return the gate validates the ID token (issuer, audience, signature against the provider's keys, `exp`, `nonce`) and then **`auth_time` must be present** and `now - auth_time <= max_age + 30 s`, and
   `(iss, sub)` must **equal the session's identity**. A missing or old `auth_time` is a refusal (`stepup_stale`), **never a pass**: fail closed. **The bound is two-sided:** an `auth_time` more than the skew
   **ahead of now** is refused as `stepup_stale` too (a login that has not happened yet is not a fresh one, and a negative age must never pass as "younger than `max_age`"; the checker of L0 has one helper for every row that
   reads it, FIX-2117, review #2116 P2-1). The ID token's `aud` must name the client; **if it holds other audiences, `azp` must be the client** or the token is refused, and **`iat` must be present and not more than the skew (30 s) ahead of now** (it is REQUIRED in an ID token, OpenID Connect Core section 2;
   UNVERIFIED here, read as a summary); L1 builds exactly this in `claimsOK`, and `nbf` is judged only when it is present (FIX-2035, review #2127 P2-1).
3. Only then is the one-time Approve token for that request id issued (single use, ten minutes, ADR-039 A1 section 2.3 keeps its other checks: `POST`, `Origin`, the fixed header, the dedicated socket).
- **Keycloak:** `prompt=login` "will always require user to actively re-authenticate" (**UNVERIFIED**: a summary of the server administration guide); `max_age` "can be currently used only to make the value shorter than
  the default five minutes" (**UNVERIFIED**, summary), so the gate sends `prompt=login` **and** `max_age` and trusts neither: it checks `auth_time`. Whether Keycloak puts `auth_time` in every ID token is **UNSTATED** in the text read.
- **GitHub:** the GitHub provider of oauth2-proxy is an OAuth 2 provider and gives the **login**, not an ID token with `auth_time` (its source sets the user from the login, **VERIFIED**). **For GitHub the answer
  is the pairing code** (`cirak oauth pair`, ADR-039): it needs the shell and so is the second factor; this is option (a) of DQ-A1-1.
- **Shyntr:** `max_age`, `prompt=login` and `auth_time` are all **UNSTATED** (section 5); until a real instance shows them, **step-up is refused for a Shyntr login** (fail closed) and Approve needs the pairing code.

## 3. Identity

**Today** the identity is the pair (GitHub login, verified primary email), both from oauth2-proxy's headers (ADR-031 section 3). In oauth2-proxy's GitHub provider the user is `user.Login` (**VERIFIED**,
`providers/github.go`): a **login can be renamed and re-registered**, which is why the email was added; the **numeric id** is not exposed (**UNSTATED**), so the pair is the best that provider gives.

**For OIDC the identity is `(iss, sub)`**, compared as exact strings: the issuer **byte-equal to the configured issuer** (and to the one in discovery), and `sub` as the provider gave it (a locally unique, never
reassigned identifier per the standard; **UNVERIFIED** here, not re-read). **Never the email**: an email can be reassigned and changed, so it is **displayed** and logged, never a key and never used to link.
Two cautions: a provider can give **pairwise** `sub` values (a different `sub` per client; Keycloak lists a pairwise subject mapper, **UNVERIFIED**), so the **client registration is part of the identity**:
changing the client id can change `sub`, and the record keeps `client_id` beside `(iss, sub)`; and the shared `sub` of Shyntr is **UNSTATED** (only a SAML `NameID` to `sub` mapping is documented).

**The person.** `console.allowed_identities` stays Cirak's own list and stays **one person** (D43). An entry gains a list of **identities**:
`{"user": ..., "email": ...}` (GitHub, as today; a GitHub entry written with the numeric id is possible when the gate speaks GitHub itself, DQ-OIDC-2) and `{"iss": ..., "sub": ..., "client_id": ...}` (OIDC).
At most **4 identities** per person. A sign-in whose identity is in **no** entry is refused (`identity`), as today.

**How the present person's entry moves over.** Nothing is rewritten: the GitHub identity stays and keeps working. The new provider's identity is **added** to the same entry (linking).

**Linking two logins to one person (linking).** Only **from a session that is already signed in** as that person, and only after **a fresh login at the new provider** (the section 2 check, `max_age=0`): the gate
shows "link this login" with the issuer and the `sub`; the person confirms; the identity is added through the guarded write path (section 4) and a journal line records who linked what (`event=console_link`,
issuer and a hash of the `sub`, never the token). **Never from the email, never by a login that arrives first**, so a second login cannot claim the person by being the same address. Unlinking is the same path and
refuses to remove the last identity of an `on` provider's matching person.

## 4. Who may enter, and the way back

**Who may enter** is **Cirak's own allowlist** (kept; the proxy is not trusted to be the only barrier): a request is allowed only when its identity is in the person's list. A provider that is up and that
authenticates a stranger lets nobody in.

**Provider settings** are in Cirak's configuration (proposed key `console.login_providers`, a **guarded key**: `issuer`, `client_id`, `client_secret_file`, `state`, `scopes`; the secret is a file, never an
environment variable or argv, with the same ancestry and mode rules as `console.gate_secret_file`, ADR-031 section 2). Writing them from the console follows ADR-039 A1 section 2.3: a **dedicated socket**
(`console.login_socket`, never the admin socket), `POST` only, every check of the S5 amendment, a per-request token, **and a fresh login (section 2) of a person already signed in**.

**Three states.** `draft` (saved; nobody can sign in with it) -> `tested` -> `on`.
- **The test** is a real login at the provider, started by a person signed in through an `on` provider, whose result is checked against section 5's list (discovery, `S256`, the signature, `nonce`,
  `auth_time`) **and** whose `(iss, sub)` equals an identity the person has **or is being linked now**. A test passes only for the exact settings that were tested: any change returns the provider to `draft`.
- **`on` needs a `tested` that is at most ten minutes old** (so a setting cannot be switched on untested, and a typo in the issuer, a wrong secret or a provider with no `S256` is found **before** it matters).
- **A wrong setting cannot close the last way in (the last way in).** The invariant: **at least one `on` provider has a person with a tested identity at it**, and the proxy path counts while `console.login` is
  `proxy` or `both`. A write that would leave none (turning the last provider off, deleting its identity, a `login=oidc` with no tested provider) is **refused** with a closed word, by the console, by `cirak
  config check` and at start.
- **A provider that is down or slow** (discovery, keys or token endpoint) answers its own sign-in with a closed error after a bounded time and **never falls through to allow**; the other `on` providers and the
  proxy path keep working (**fail closed** per provider, open for the others). Keys are cached for a bounded time and refetched on an unknown `kid` at most once a minute.
- **The break-glass:** `cirak console login reset` (from a shell as the Bridge user, like `cirak oauth pair`) sets `console.login=proxy`, turns every provider to `draft` and keeps the identities. **A shell is
  the second factor of this change** (decided: D144 on DQ-OIDC-4, audited, and the console never closes the last way in). The GitHub way in via oauth2-proxy stays until the maintainer removes it by a separate decision.

### 4a. Counts and the way in (D147, D148)

The login routes must never be able to close another way in. Behind one reverse proxy every browser has the same TCP peer (ADR-031 section 3 stands: the peer is the TCP peer, `X-Forwarded-*` is not read), so **a
count per peer cannot tell a person from a flood**. Therefore:
- **The proxy secret is checked first, in constant time, on every route** (the console, the write surface and the code host); with it, a valid session of the gate's own login. **A request that carries the right secret
  or a valid session is never refused by any failure count, none of its refusals is counted, and no count is looked at before that check.** The failure budget only slows requests that brought neither.
- **Failures of `/login/oidc/*` and refusals of a forged or unknown session cookie never count into the budget of the forward-auth path**, and a login in flight is held by the browser (section 2, step 1), so a flood of
  starts cannot push a person's login out and there is **no per-peer or global cap** of logins in flight to fill.
- **Calls to the provider are bounded** (a few at once, each with a short timeout); past that a **new** login is answered "try again" and counts against nobody; the forward-auth path and a valid session never wait for it.
- The tests use **one** peer address for everybody, as behind a proxy, and go through every closed refusal of the gate from it (D148).

## 5. What each provider must support (a checklist)

A provider is accepted only if the stand-in's checks pass against it. **VERIFIED**/**UNVERIFIED** is what the reads of 2026-12-26 showed; **UNSTATED** means the pages did not say it.

| # | Item | Keycloak | Shyntr |
|---|---|---|---|
| 1 | Discovery at `/.well-known/openid-configuration`; `issuer` equals the configured issuer | `/realms/{realm}/.well-known/openid-configuration` (**VERIFIED**) | listed in its quick start at `/.well-known/openid-configuration` (**VERIFIED**); the document's content **UNSTATED** |
| 2 | `code_challenge_methods_supported` contains **S256**, PKCE on the authorization-code flow | a per-client PKCE method, "S256" (summary; **UNVERIFIED**); the FAPI profile enforces S256 (**VERIFIED**). **TEST RESULT** (L0, PR #2042, CI job 160762931238, Keycloak 26.8.4 `start-dev`, image `quay.io/keycloak/keycloak@sha256:d6fa62cdbf02f731d58ecc23d26dc90d3696a7bd839d6452189ad19b454bb165`, 2026-12-26): `S256` is advertised in `code_challenge_methods_supported` and a code exchange with an S256 verifier succeeds (**VERIFIED by test**) | "PKCE enforcement" appears only as test coverage in the README; **UNSTATED** |
| 3 | Signed ID token: RS256 or ES256 (`alg: none` and HMAC refused), keys at `jwks_uri` | **TEST RESULT** (L0, PR #2042, CI job 160762931238, Keycloak 26.8.4 `start-dev`, image `quay.io/keycloak/keycloak@sha256:d6fa62cdbf02f731d58ecc23d26dc90d3696a7bd839d6452189ad19b454bb165`, 2026-12-26): the ID token verifies with the key set at `jwks_uri` under the checker's RS256/ES256-only verifier (**VERIFIED by test**; the algorithm Keycloak used by default was not logged, the checker reports only pass) | no algorithm named; keys generated if none given (**VERIFIED**) |
| 4 | `prompt=login` honoured | "will always require user to actively re-authenticate" (**UNVERIFIED**, summary); a forum thread reports it did not work for one user (**UNVERIFIED**, old). **TEST RESULT** (L0, PR #2042, CI job 160762931238, Keycloak 26.8.4 `start-dev`, image `quay.io/keycloak/keycloak@sha256:d6fa62cdbf02f731d58ecc23d26dc90d3696a7bd839d6452189ad19b454bb165`, 2026-12-26): `prompt=login` showed the login form again although a session existed (**VERIFIED by test**) | **UNSTATED** |
| 5 | `max_age` honoured and `auth_time` in the ID token | `max_age` only to shorten the default (**UNVERIFIED**); `auth_time` **UNSTATED**. **TEST RESULT** (L0, PR #2042, CI job 160762931238, Keycloak 26.8.4 `start-dev`, image `quay.io/keycloak/keycloak@sha256:d6fa62cdbf02f731d58ecc23d26dc90d3696a7bd839d6452189ad19b454bb165`, 2026-12-26): `auth_time` is in the ID token when `max_age` is asked; `max_age=1` after the session aged 3 s forced a new login and a fresh `auth_time` (**VERIFIED by test**) | **UNSTATED** both |
| 6 | `sub` stable, never reassigned; pairwise or not stated | a pairwise mapper exists (**UNVERIFIED**); the default **UNSTATED**. **TEST RESULT** (L0, PR #2042, CI job 160762931238, Keycloak 26.8.4 `start-dev`, image `quay.io/keycloak/keycloak@sha256:d6fa62cdbf02f731d58ecc23d26dc90d3696a7bd839d6452189ad19b454bb165`, 2026-12-26): `sub` was the same across four logins of one user in one realm and one client, with no pairwise mapper (**VERIFIED by test**; a pairwise `sub` differs per client, not per login, so this row does not show whether the realm has a pairwise mapper) | **UNSTATED** for OIDC |
| 7 | Logout: the `end_session_endpoint` | a logout endpoint `/realms/{realm}/protocol/openid-connect/logout` (**VERIFIED**); the discovery field name **UNSTATED** | only the SAML single logout is described (**VERIFIED**) |
| 8 | The login is an OIDC provider a client can log in with | yes | **a broker**: its documented combinations name "OIDC client -> LDAP", "SAML client -> OIDC provider" and a local user system; **OIDC client to an OIDC upstream is not listed** and the overview says "not a generalized any-to-any routing engine" while the README says "any-to-any" (**VERIFIED**, the two disagree) |
| 9 | Maturity | a long-lived product | docs 1.1 current; **no release tag was visible**; Apache-2.0 (**VERIFIED**) |

**Reading the table.** Keycloak is the first provider because most rows are documented (1, 2, 7, partly 4 and 5); the rows marked UNVERIFIED are **checked by the stand-in and by one run against a real
Keycloak before the slice is accepted** (L0 turns them into a test result against a temporary official Keycloak container in CI, pinned by digest; no instance of the maintainer is ever contacted by a worker). Shyntr cannot be accepted from documentation: rows 2 to 6 are **UNSTATED**, so L4 begins after Shyntr is installed under `nevzatcirak.com` (D144) with a live check there, and the
checklist, and **a provider that fails row 2 or 5 is refused for step-up** (it may still be accepted for sign-in if rows 1, 2 and 3 pass).

**The stand-in provider in CI.** An in-process test provider (the package `internal/oidccheck/oidctest` of L0, PR #2042, an `httptest` server; the checker is `internal/oidccheck`): discovery, keys, authorize, token, with **knobs** that each produce a
defect the gate must refuse: a wrong `iss`, a wrong `aud`, `alg: none`, an HMAC token signed with the public key, an expired token, a wrong `nonce`, a missing `auth_time`, a stale `auth_time`, an `auth_time` a day **ahead** of now (in the token of one request only, so the first walks look honest), a provider
that ignores `prompt` and `max_age`, an unknown `kid`, no `S256` in discovery, a discovery document whose `issuer` differs from its URL, a down provider and a slow one. The same tests are the
**checklist runner** (`cirak console login check`), so a real provider is judged by the code that judged the stand-in.

### Slices

At most five, one PR each, RED first, mutants named, **two independent security reviews for every slice of this code (D144)**; none before rc.24 and none before #2019 is merged. L0 to L3 do not wait for Shyntr.

| Slice | What | First RED tests |
|---|---|---|
| **L0** | the stand-in provider with its fault knobs and the checker (no login code in the gate), and a CI case against a temporary official Keycloak container pinned by digest that turns rows 4 to 6 (and `S256`, `auth_time`) from UNVERIFIED into a test result | each knob makes exactly one check fail; a clean stand-in passes all; a provider without `S256` fails row 2; the Keycloak case skips (never passes) where no container can run |
| **L1** | the gate's login for **Keycloak**: code flow with PKCE S256, `state`, `nonce`, ID-token validation, signed session, identity `(iss, sub)` against the person's list, `console.login=proxy` byte-identical to today | an `alg: none` token, a wrong `aud`, a wrong `nonce`, a replayed, foreign or cookie-less `state`, a token whose `aud` holds other audiences without `azp`, an unknown `sub` are each refused and journalled with a closed reason; the proxy path is unchanged when the key is `proxy`; **a request that carries the right proxy secret or a valid session is never refused by a failure count, whatever the login routes have seen (D148)** |
| **L2** | the identities list, the states `draft` / `tested` / `on`, the last-way-in invariant, `cirak console login reset`, the guarded key and the dedicated socket | an `on` without a fresh `tested` is refused; a write that leaves no way in is refused by the console, `config check` and start; a link from an unsigned-in session is refused; the email never links |
| **L3** | the step-up on Approve (the gate side of ADR-039 A1 M1) | a missing, stale or **future** `auth_time` refuses (`stepup_stale`); `(iss, sub)` of the step-up must equal the session's; the token is single use and bound to the request id |
| **L4** | **Shyntr**: starts after Shyntr is installed under `nevzatcirak.com` (D144); the checklist against that instance, the deltas | rows 2 to 6 recorded VERIFIED or the provider refused for step-up |

## 6. What this does not do

No code, no key, no change to oauth2-proxy, Traefik or the deployment (the desk's). It does not give the connector a second login path: `/mcp` stays under ADR-039. It does not make the GitHub login stronger
than it is: **GitHub has no `auth_time`**, so for GitHub the pairing code stays the only second factor. It does not choose the maintainer's identity provider.

## 7. Not done, not verified

Every statement about oauth2-proxy, Keycloak and Shyntr is from pages read on 2026-12-26 without a revision date; the Keycloak page `securing_apps/` returned 404 and the server administration guide was read
through a summary, so rows 3 to 6 of Keycloak are **UNVERIFIED**; Shyntr's docs were read on a mirror (`shyntr-docs-home.pages.dev`; the README names `docs.shyntr.com`) and many pages were not read
(admin API, headless login and consent, multi-tenancy). OIDC Core sections 3.1.2.1 and 3.1.3.7 were summarised, not read verbatim. Whether the gate's signed login cookie can carry an OIDC session, and how
Traefik's forwardAuth is arranged around `/login/*`, are **UNVERIFIED** and belong to L1 and the desk.

## 8. Answered by D144 (the maintainer, 26 December), and what stays open

The five questions of the first revision were answered "as recommended" (D144 on #117; the record stays PROPOSED until its review). Nothing here is the worker's decision.

- **DQ-OIDC-1: yes.** The console gate does the OIDC login itself (option C, section 1).
- **DQ-OIDC-2:** GitHub stays as it is, behind oauth2-proxy (section 1, option (a)). The gate does not speak GitHub's OAuth 2; the identity of a GitHub person stays the pair of ADR-031 section 3.
- **DQ-OIDC-3** follows from D141: a fresh login (section 2) for a person signed in through OIDC, the pairing code for GitHub. Console approval for a GitHub-only person is not built.
- **DQ-OIDC-4: yes.** One command on the server is the way back in (`cirak console login reset`, section 4), audited; the console never closes the last way in.
- **DQ-OIDC-5 (planner):** at most 4 identities per person, one person now (D43).
- **Two independent security reviews for every slice of this code.**
- **DQ-A1-3 (ADR-039 A1): yes, after S6.** ChatGPT through CIMD with an allowlist of exact client documents, never DCR; until then ChatGPT stays on its present gateway. His ChatGPT plan is **Plus**: S7 must state what a custom connector can do on Plus **from the current official pages** (not read in this record; UNVERIFIED).
- **Keycloak:** he has a running instance under `nevzatcirak.com`. CI uses the stand-in and a temporary Keycloak container; **his instance is for the live check only**, with a client of its own made by him, no change to existing clients or realms, and **no worker contacts it**.
- **Shyntr** is not running yet; it **will be installed under `nevzatcirak.com`**. L4 starts after that, with a live check there.

**Still open (none blocks L0):** the deployment of `/login/*` around forwardAuth (the desk's, section 1); whether the gate's signed login cookie can carry an OIDC session (L1); the rows of section 5 that L0 turns into results.

## 9. Slice L1 as built (task #2083)

**Status: BUILT in PR #2083's branch, not merged (merges stay closed until the rc.23 tag), PROPOSED until its two security reviews.** This section is what the code does; sections 0 to 8 are unchanged.

- **Keys.** `console.login` (`CIRAK_CONSOLE_LOGIN`): `proxy` (default; the gate is byte for byte what it was) or `both`. `oidc` alone is **refused** by the parser, `config check` and the start: the way back in (L2, `cirak console login reset`) does not exist yet, and the console never closes the last way in (DQ-OIDC-4). `console.login_providers` (`CIRAK_CONSOLE_LOGIN_PROVIDERS`): a JSON array of **one** provider `{issuer, client_id, client_secret_file, identities: [{sub, name}]}`, strict (no unknown or duplicate field, no trailing data; the issuer `https`, no trailing slash, query, fragment or user; 1 to 4 identities; a `sub` of 1 to 255 printable bytes, distinct). The secret is a **file** read under the gate secret's rules (`0600`, owned by the service user, private ancestors, no link; 8 to 512 printable bytes). Both keys are guarded.
- **Routes**, GET only, on the **first** `console.hosts` entry only, behind the gate's Host and Origin checks (and, since D147, **no failure budget**: nothing of these routes counts into the budget of the forward-auth path and no budget is looked at before them): `/login/oidc/start`, `/login/oidc/callback`, `/login/oidc/logout`. With no provider the three paths do not exist (404, as any unknown path).
- **The flow.** `start` reads the discovery document (issuer **byte-equal** to the configured one, `S256` offered, `https` endpoints) and makes `state`, `nonce`, a PKCE verifier and an id from `crypto/rand` and **seals them, with the time, into the `__Host-cirak_oidc` cookie** (AES-256-GCM, a key made at start and held in memory only, ten minutes, `Secure`, `HttpOnly`, `SameSite=Lax`): the gate keeps **nothing per start**, so no number of starts, from one address or many, can push a person's login out, and there is no cap to fill (D147, review #2095 P2-1; the first design of this slice held a table with a per-peer cap, which behind one proxy was one cap of four for everybody). A restart ends the logins in flight. It redirects with `response_type=code`, `client_id`, the exact `redirect_uri`, `scope=openid`, `state`, `nonce`, `code_challenge` (S256). No `prompt` and no `max_age` (the fresh login is L3). `callback` needs exactly one `state` and exactly one cookie that **opens** and holds that `state` (constant time), is younger than ten minutes and has **not been used for an exchange before** (a cookie is good for one exchange: its id is remembered until it expires, in a set of at most 4096 used only after a cookie opened; when full the oldest mark goes, so it never turns a person away). A cookie that does not open, or does not match, is refused `state` **before any call to the provider**; an `error` answer or an `iss` parameter that is not the issuer (RFC 9207) is `provider_error`; the code is exchanged at the token endpoint with the verifier (`client_secret_basic`, or `client_secret_post` when only that is advertised), and the response must be a Bearer token with an `id_token`. The ID token must verify (RS256 or ES256 with a key of the provider's key set; `none`, HMAC and others refused: the L0 verifier, `oidccheck.VerifyIDToken`), `iss` equal to the issuer, `aud` the client id (a list needs `azp` equal to it), `nonce` equal, `exp` in the future (30 s skew), `iat` present and `nbf` (when present) not in the future, and `sub` valid; the key set is cached ten minutes and fetched again for an unknown `kid` at most once a minute. Then `(iss, sub)` must be in the list (`identity`): the e-mail is never read.
- **The session.** A random 256-bit id in the `__Host-cirak_session` cookie (`Secure`, `HttpOnly`, `SameSite=Lax`, `Path=/`, no `Domain`); the gate holds only its SHA-256 in memory with the operator label (the identity's `name`, or `oidc-` and eight hex digits of a hash of `iss` and `sub`) and an expiry (eight hours; at most 16 sessions, the oldest goes). A request is proven by a session **or** by the proxy path (`secret`, then `identity`, as before): with no session the refusal words are the proxy path's. Logout deletes it at once. The write surface (`POST`) accepts either proof and keeps every other check of the S5 amendment (`Origin`, the fixed header, `Sec-Fetch-Site`).
- **The journal.** `console_access` gains `via=oidc` for the login routes and for a request a session proved; a proxy-path line is unchanged. A refusal carries one of the closed reasons `state`, `provider_error`, `provider_down`, `token_exchange`, `id_token`, `identity`; no token, code, `state`, `sub` or provider text is written. A provider that is down, slow (5 s per call) or not acceptable answers `503` (or `502` at the callback) and **never** falls through to allow; the proxy path keeps working. **The calls to the provider are bounded (D147):** at most four at once and 5 s each; past that a new login (a start that needs the provider, a callback that needs the exchange) is answered `429` `try again` with `Retry-After` and the journal reason `busy`, and counts against nobody; a busy callback does not use its cookie up, so the same link works once a slot is free. The forward-auth path and a valid session never use a slot. The token response must say `token_type` Bearer (a test pins it, review #2095 P3-1).
- **The secret first (D148, review #2107 P1-1' and P2-1'; sharpens D147).** Behind one reverse proxy every browser has the same TCP peer (ADR-031 section 3 stands: the peer is the TCP peer, `X-Forwarded-*` is not read), so a count per peer cannot tell a person from a flood. So the order is this, on **every** route (the console, the write surface and the code host): the proxy secret is checked **first**, in constant time, and with it a valid session of the gate's own login. **A request that carries the right secret or a valid session is never refused by a failure count, none of its refusals is counted, and no count is looked at before that check** (a refusal of such a request is its own reason, `identity`, `host`, `origin`, `csrf`, and never `rate`). The failure budget (ten per minute per peer, then 429 for a minute) slows **only requests that brought neither**, a forged cookie, a guessed secret, anonymous requests included. The login routes count into nothing and look at no count. So no list of "which refusal counts where" has to be complete, and the sentences of the first design ("a flood from one address only replaces its own logins", "the victim's own address must not be locked out", and the session budget of D147's first build) are gone. One test goes through every way the gate refuses, GET and POST, from the single proxy address, fifty times each, and then asks for a good forward-auth request and a valid session (both 200)
- **Logout.** A request to `/login/oidc/logout` that carries `Sec-Fetch-Site` with any value but `same-origin` or `none` (or several values) is refused `403` and the session stays, because `SameSite=Lax` would send the cookie on a link from another site (review #2086, P3-1); a client with no such header is as free as before.
- **Two readings, kept as they are (review #2086, P3-2 and P3-3).** (a) The `iss` parameter of the callback (RFC 9207) is refused when it is wrong and accepted when it is absent; the discovery flag `authorization_response_iss_parameter_supported` is not read. With one provider configured by the operator there is no second issuer to mix up, and the ID token's own `iss` is checked in every case. (b) The redirect URI is `https://<first host of console.hosts>/login/oidc/callback` with **no port**: a console served on a port other than 443 cannot match it, and that case is not supported in this slice.
- **Not built (by design of the slice).** The code-server hosts stay on the forward-auth path. The provider's logout (`end_session_endpoint`) is not called: the gate's session ends, the provider's does not. The write surface's project audit line names the operator but not `via`. Sessions do not survive a restart. Editing the provider from the console, the states `draft`/`tested`/`on`, the way back in, linking, the fresh login on Approve and Shyntr are L2, L3 and L4.
- **Deployment (the desk's, UNVERIFIED here):** forwardAuth rejects a request before the gate sees it, so `/login/oidc/*` and the requests that carry the session cookie must reach the gate without it (a second console host or a path exemption).
- **Tests.** Against the L0 stand-in: every fault knob (`WrongIss`, `WrongAud`, `Expired`, `WrongNonce`, `AlgNone`, `HMACWithPublic`, `UnknownKid`) is refused with no session and no upstream call; `Down`, `NoS256`, `IssuerMismatch` and `Slow` never give a page or a session; a replayed, foreign, missing, doubled or old `state`; a stranger's `sub` and look-alikes; a wrong client secret; the session's expiry, logout, a guessed or doubled cookie and the cap; the key refetch limit; the strictness of the routes. The Keycloak container case of L0 stays the check against a real provider; a login against Keycloak itself is the live check, which only the maintainer makes.

## 10. Slice L2a as built (task #2193)

**Status: BUILT in its PR, not merged; PROPOSED until its two security reviews.** What this slice does of the L2 row of section 5, and what it leaves.

- **The state is a file, not a table of the gate.** `console.login_state_file` (a guarded key, required with `console.login=both` or `oidc`) names a `0600` file: `{version, state, digest, tested_at, tested_sub, forced_proxy, reset_at, ticket_hash, ticket_until}`, strict (no unknown field, one object, at most 4096 bytes, not a link, no group or other access). It holds no secret and no token. `internal/console/loginstate` reads and writes it whole and atomically. An unreadable or foreign file is **never read as `on`**.
- **A state belongs to its settings.** `digest` is the SHA-256 of the issuer, the client id, the secret file's path and the sorted identity subjects (a name is a label and not part of it). A provider whose digest differs from the file's is `draft`, whatever the file says: "any change returns the provider to `draft`" without the gate having to see the change.
- **draft, tested, on.** `Test` (the gate, after a passed test) needs the subject to be one of the identities and gives `tested`; `On` (a shell) needs `tested` for exactly these settings, a tested subject that is still an identity, and a test **at most ten minutes old**; `Off` (a shell) is refused with `login_last_way_in` when it would leave no way in. People sign in, and a session counts, **only while the provider is on** (and the reset's mark does not stand): a reset or a turn-off ends every session of the gate's login at once, and a login that began while on is refused (`provider_off`) if the provider is off when it comes back.
- **The test is the act of a person with a shell.** `cirak console login test` makes **one ticket** (128 random bits, ten minutes, replaced by the next, only its hash kept) and prints `https://<first console host>/login/oidc/test?ticket=...`. The route is GET, outside forward-auth (it reads no proxy identity), takes exactly one `ticket`, spends it once (a wrong value spends nothing), and runs the L1 flow with a **sealed** test flag (the browser cannot change it). A passed test records `tested` and makes **no session**; a subject that is nobody's is `identity`, recorded as nothing. Its refusals never count into the budget of the forward-auth path (D147, D148).
- **The last way in.** `console.login=oidc` is accepted: the forward-auth path is a way in unless the provider is **on, for these settings, with a tested identity**; a state file that cannot be read **keeps the proxy path open**. The code hosts stay on the forward-auth path in every mode. The gate's start and `cirak config check` refuse `oidc` that would leave no way in (`CheckWayIn`).
- **The break-glass, `cirak console login reset`,** as the service user, needs no provider, no host and no readable file: it writes `draft`, the reset's mark (`console.login` is read as `proxy`) and the time, drops any ticket, and keeps the identities (they are the configuration's). No restart. `on` after a new test ends the mark.
- **Not built in this slice (L2b):** the guarded **write socket** and the console page to edit the provider and to link a second identity (the identities list is still `console.login_providers`, at most four, with the fresh-login rule for linking), and the page's `tested` button. The test and the turn-on are shell commands until then. Two processes that write the file at once (the gate recording a test while a shell runs `on`) are serialized only within a process: the last write wins, and a lost `tested` only means the operator tests again.
- **Tests.** `internal/console/loginstate` (the machine, the ticket, the file), `internal/console/login_l2_test.go` against the L0 stand-in (a draft provider has no start; a test makes `tested` and no session; the ticket route; a stranger; the reset ends sessions at once; oidc closes the proxy path only while on; a broken file keeps it open), `cmd/cirak/consolelogin_test.go` (the commands, the way back in over a broken file, `config check`).
