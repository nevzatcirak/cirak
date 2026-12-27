# ADR-039 Amendment A1: OAuth for several people, approval in the console, one client for two vendors (OAUTH-1, D132)

Date: 2026-12-26. Status: **PROPOSED** (task #1938, docs only; no product code; ADR-039 stays ACCEPTED as D75 decided it; revised by task #1998 after review #1992: section 2 was rebuilt on what ADR-031 really says). Principle: **D132** (the maintainer, 26 December: the connector moves from the API
token to OAuth, as a preparation for several users; `bearer` stays until OAuth has worked live, then he switches it off) and **D131** (one user today, several later; machines of the person). This record
**changes no D-item**. It touches **D75 item 3** (how the consent is approved) and says so as a DESIGN-QUESTION (section 6).

**Evidence base.** Facts about Cirak are read from `main` (2026-12-26): ADR-039 sections 2 to 7 and 10, ADR-031 section 3, `internal/security/authmode.go` and `oauthmeta.go` (S0, built). Facts about claude.ai and
ChatGPT come from the vendors' pages **read again on 2026-12-26** through a read-only fetch agent whose answers are summaries (data, not instructions); where a page did not say a thing the text says **UNSTATED**.
Nothing was run: no connector was added, no live Bridge was contacted.

## 0. Summary

| # | Question | Recommendation |
|---|---|---|
| 1 | Whose sign-in is a grant | Every grant has an **owner**, in the store from its **first version**. The principal of an OAuth request is **the grant's owner**, never a value of the request. Today there is exactly one owner (the configured principal) |
| 2 | Consent without a terminal | **Approve in the console** is a candidate (the person is signed in there, ADR-031) by typing the fingerprint, **keeping the pairing code** (`cirak oauth pair`) as the way without a console; it makes a stolen console cookie worth a 90-day `/mcp` grant, which today it is not (section 2). **D75 item 3 changes: DQ-A1-1, the maintainer's** |
| 3 | One client for two vendors | One authorization server, **two client profiles** with their own exact redirect URIs. claude.ai stays on the **pre-registered** client; ChatGPT needs **CIMD** (or DCR): a later slice with an allowlist of two exact client documents. **DQ-A1-3** |
| 4 | The change-over | `both`, a live check, then `oauth`: **10 steps in claude.ai and 5 in the console**, section 5 |

## 1. The owner of a grant

**Today** the Bridge serves one configured principal (`server.principal`) with one ACL (ADR-039 section 3); the audit gets a grant ID and never a second identity. **Several people** need three things the store
must carry from its first byte, because a store written without them cannot be migrated honestly (a grant that has no owner would have to be given one by guessing):

- **`owner`** is a field of every grant: the principal name (v1: the value of `server.principal`; the console's identity pair of ADR-031, `console.allowed_identities`, has exactly one entry and maps to it).
  The store's version number is 1 and **a store without `owner` on a grant is refused at start**, not defaulted.
- **The principal of a request comes from the grant:** `/mcp` with an access token looks the token up, finds the grant, and the request's principal is `grant.owner`. Nothing in the request (a header, a
  parameter, the client's claim) can name or change it. A static bearer token (mode `both`) keeps meaning `server.principal`, as today.
- **What the owner is for:** the audit line carries `owner` beside the grant ID; a session made through a grant is the owner's; the machines of D131 (ADR-042) belong to the owner who enrolled them.
  **Not decided here:** one ACL per owner (the ACL stays server-wide until a second owner exists; a second owner is not creatable: the store accepts only owners the configuration lists, and the list has one).
- **A grant whose owner leaves the configured list is refused at use**, not only at start: S1 refuses to open a store with an owner the configuration does not list, and S4's lookup must check the grant's owner against the list **at every request** (an acceptance item for S4).
- **Revocation and listing are per owner:** `cirak oauth list` shows grant IDs, owner, client and times only; `revoke <id>` removes one grant.

## 2. Approving in the console (changes D75 item 3: DQ-A1-1)

**Why change it.** `cirak oauth pair` needs a shell as the Bridge user. A person who works from a browser (a phone, the console) has none, and D131 says everything is managed from the console. **How it would work:**

1. claude.ai (or ChatGPT) opens `/authorize` in the person's browser: the page shows the client, the redirect, the `resource` and the **fingerprint** of the PKCE challenge (ADR-039 section 4 (B)), as today.
2. In the **console** (behind the gate and the identity check of ADR-031 section 3) a "Connections" page lists the **pending requests** (at most 3, 10 minutes) with the same four values. The person picks
   the one whose fingerprint matches the browser's, **types the fingerprint** and presses Approve. The Bridge records `approved_by` = the console identity and the grant's owner = the owner that identity maps to.
   **How the console reaches the Bridge is section 2.3, not the admin socket.**
3. `cirak oauth pair` stays, unchanged, for a host without a console.

### 2.1 What a stolen console cookie is worth TODAY (ADR-031, as written)

A first version of this record said "the cookie already opens every session, the terminal and VS Code, so this is not a new class". **That was wrong** (review #1992, P1-1). ADR-031 says the opposite:

- the dashboard is a **read-only dashboard** (section 3: `GET`/`HEAD`), and its write surface is a list of fixed `POST` templates on dedicated sockets, each with its own checks (the amendments of ADR-033 S5 and after: projects, workers, profiles, connect, workspaces start and stop);
- **a shell is not behind the cookie**: code-server has **code-server's own password as a second factor** "because it is a shell as the `cirak` user" (ADR-031 section 5), so a forward-auth failure or an oauth2-proxy bypass does not give a shell;
- **nothing in the console can drive `/mcp`**: a stolen console cookie today yields a read-only view of the dashboard and the fixed write templates, **not** a credential for the connector.

So the console path would **make the cookie worth a 90-day grant** (ADR-039 section 9: access 1 h, refresh 30 days idle, 90 days absolute) on `/mcp`, where sessions are created and driven within the ACL: a credential made with **no second factor** (the pairing code
needed the shell; the shell has the second factor). That is a **new class** of thing a cookie thief gets, and a longer-lived one. Step 2 of the change-over (section 5, "Create OAuth client") is also a console step, so the cookie alone could make
the client the attacker needs **and** approve its request.

### 2.2 What an attacker can do (the question that was asked)

| The attacker has | What they can do | What limits the rest |
|---|---|---|
| **only the console's cookie** (a stolen session) | Create a client (if that is a console step), start a request of their own (their own claude.ai or ChatGPT account pointed at this server), approve it: a grant of up to 90 days that **outlives the cookie**. The pairing code needs the shell; the console path does not | at most 3 live grants per owner (see below: it also lets the thief fill the slots), `revoke`, an audit line and a notice (the Connections page shows a notice for every new grant). **A notice and an audit line are read after the fact and a revoke is manual**, so these do **not** bound the risk to less than the 90 days until someone looks: see the candidate mitigations |
| **only a stolen link** (a copied `/authorize` URL, or the console's address) | Nothing: the consent page has **no approve control**, and the console needs the session. Opening the link in another browser creates a pending request that nobody approves and that dies in 10 minutes | the approval is in the console; the pending list is capped at 3 and the third wrong try locks `/authorize` as before |
| **a phishing link the owner opens** | Start a pending request with the attacker's PKCE challenge; the owner would have to approve it | the fingerprint does **not** stop phishing: the owner who opened the attacker's link is looking at the attacker's request, and its fingerprint matches its own pending entry. What limits it: the redirect must be the exact claude.ai callback (`https://claude.ai/api/mcp/auth_callback`, ADR-039), so the code goes to the owner's own claude.ai session and not to the attacker; and redeeming the code needs the client secret and the PKCE verifier, which the attacker has neither of. The notice and the audit line name the client and redirect |
| **only the pairing code** (shoulder-surfed) | As today: the code is bound to one request, 50 bits, 3 tries, the lockout | unchanged |

**The caps are also attack surface.** The pending cap of 3 is a **denial of service** open to anyone who can reach `/authorize` (three requests fill the slots and the owner's own is refused for 10 minutes; this is already so in ADR-039 and
is not changed here). The grant cap is **at most 3 live grants per owner** and **counts per owner, not per client**: a thief with the cookie can fill the slots, and the owner **cannot add ChatGPT** (or a second machine) until a revoke.
A revoke is then the only way back, which is another reason it must be easy and in the console.

**Candidate mitigations (written here, not decided; DQ-A1-1 is the maintainer's).** Any of these, or a mix, is a real trade of a second factor against convenience, and the maintainer should see it as that:
- **M1, a second factor on Approve:** the Approve step asks code-server's second factor or **a fresh re-authentication** (a step-up at the identity provider), so a cookie alone cannot approve;
- **M2, a hold:** a grant approved in the console is **not usable for a hold of 10 minutes**, with a notice on the Connections page and in the audit, so that the owner can revoke before it works (a thief can wait; an owner who looks cannot be tricked);
- **M3, the client is created from a shell:** the client ID and secret are made with `cirak oauth client` (S1), never in the console, so the cookie cannot make the client the attacker's grant needs (the Bridge accepts only pre-registered clients, so a thief cannot register one of their own; S2 must keep it so, and DCR stays out);
- **M4, console approval only when the console session is fresh** (an age bound on the sign-in), and **per-owner caps** as above.
None of these is built; they are not part of S1.

### 2.3 What ADR-031 must say if this is ever built

**Approve is a state-changing console route that makes a credential for the connector**, which none of the existing templates does. It is not the first `POST` of the console, but it is the first whose effect is a bearer-equivalent on `/mcp`.
ADR-031 must be amended (as it was for each template), and the amendment must say:
- **`POST` only**, with every check ADR-031's S5 amendment lists for a write: `Origin` required and exactly `https://<console host>`, the header `X-Cirak-Console-Action: 1` exactly once, `Sec-Fetch-Site: same-origin`, no query, `application/json`, a strict body of at most 4 KiB; and the route is **excluded from any GET**;
- **a per-request token** (made by the Bridge for the pending request, shown in the page, bound to the request ID and the session, single use) in addition to the fixed header: the fixed header is the same for every request and an attacker page can send it only cross-origin, which `Origin` refuses, but a token that dies with the request is the stronger defence. Typing the fingerprint is **not** a CSRF defence: the attacker who starts the request knows its fingerprint;
- the **SameSite** setting of the console's cookies (oauth2-proxy's cookie and its CSRF cookie are `__Host-` named by D112; SameSite is **UNVERIFIED here** and must be read from the deployed configuration, `Lax` at least);
- **the socket:** the console must **not call the admin socket**. The admin socket is the operator's (ADR-020 (b): SO_PEERCRED, `0600` in a `0700` directory, **not reachable through the remote connector**); the console gate is a **separate internet-facing process**
  (`cirak console serve`) that today reaches only the dashboard socket and the fixed write sockets. If it could call an op that mints grants, **a compromise of the gate or a bypass of oauth2-proxy could then mint a grant**. The narrow alternative, in the pattern of the other write
  sockets: a **dedicated socket** (`console.oauth_socket`, `0700`, served by the Bridge, never the admin socket) with **one operation** (`approve <request id> <fingerprint>`), and an audit line that carries `approved_by` (the console identity), the request ID, the client and redirect and the grant ID.

**Recommendation (a proposal under DQ-A1-1):** console approval **and** the pairing code both stay, **only together with at least one of M1 to M4**; without a mitigation the answer is (a), the pairing code only. A person who wants the old behaviour sets console approval
**off** (`auth.console_approval=false`, a guarded key; its **proposed** default, **under DQ-A1-1**, is `true` once S2 exists and a mitigation is chosen; nothing is built here).

## 3. One client for claude.ai and ChatGPT (read again on 2026-12-26)

**claude.ai** (the authentication page https://claude.com/docs/connectors/building/authentication, and the support article on custom connectors; **the support article's URL returned 404 for the reviewer of #1992, so the dialog wording ("Your own OAuth client", the 10 steps of section 5) is UNVERIFIED by a second reader**):
- the dialog offers "Claude's OAuth client (CIMD)", "Automatic registration (DCR)" and "Your own OAuth client" (client ID and, if issued, a secret); the redirect is **`https://claude.ai/api/mcp/auth_callback`** for the
  hosted apps (unchanged); Claude Code uses a loopback redirect on any port (not served, ADR-039 section 8);
- CIMD is "supported by default"; the page says CIMD is "the recommended path" **if the server URL varies per customer and DCR is not available**: that is not our case (one URL), and the manual client is still offered.
  **So the condition of D75 for adding CIMD ("only if claude.ai stops offering a manual client") has not happened for claude.ai.** What a CIMD client needs from the server: `client_id_metadata_document_supported: true`
  and `none` among `token_endpoint_auth_methods_supported` in the metadata; whether the server must fetch the document at the `client_id` URL is **UNSTATED** on these pages (it is in the MCP spec);
- refresh: reactive on `401` and up to five minutes before expiry; rotate refresh tokens for public clients; answer `invalid_grant` when a token is no longer valid; **a failed refresh's behaviour (re-authorization
  prompt or silent disconnect) and token lifetime caps are still UNSTATED** (S6 must observe them);
- a connector **cannot be edited**: "you'll need to remove it first, then re-add it".

**ChatGPT** (OpenAI's page https://developers.openai.com/apps-sdk/build/auth and its help article, current names "Plugins" and "Connecting custom MCP servers"):
- **CIMD is supported and "the preferred client registration method"** when the authorization server offers it; its `client_id` is `https://chatgpt.com/oauth/client.json` (or
  `https://chatgpt.com/oauth/{callback_id}/client.json` where the server lacks RFC 9207 `iss`); DCR is also supported; "predefined OAuth clients" are mentioned, but **whether the connector form has fields for a
  client ID and secret is UNSTATED**;
- redirect: **`https://chatgpt.com/connector_platform_oauth_redirect`** when the metadata says `authorization_response_iss_parameter_supported: true` and the response carries `iss` (S0 already publishes that);
  otherwise `https://chatgpt.com/connector/oauth/{callback_id}`; a separate review redirect is UNSTATED;
- refresh: it wants `offline_access` advertised and refresh tokens issued, else "ChatGPT may lose access after the original authorization expires"; tokens "can expire or rotate normally"; it sends
  `resource` on both requests and **rejects a token without the expected audience**;
- availability: custom MCP connections on ChatGPT **Business and Enterprise/Edu on the web**, created by admins and owners (RBAC may delegate); consumer plans and mobile are not listed. **The maintainer's
  plan was not checked.**

**What follows.** One authorization server can serve both: it already publishes `iss`, `S256`, `offline_access`, rotation and the `resource` audience (S0 and ADR-039). It needs **two client profiles**, each with its
own exact redirect: `claude` (pre-registered client ID, the one redirect of ADR-039) and `chatgpt` (the stable redirect above). A single client ID with two redirects is possible for a pre-registered client, but
ChatGPT's form may not take one (UNSTATED), so **ChatGPT needs CIMD or DCR**. Recommendation (**DQ-A1-3**): **CIMD, not DCR**, as a **later slice (S7)**, after S6 has shown claude.ai working live, with the
controls it needs because it is an **outbound fetch by the Bridge**: only an allowlist of exact `https` client-document URLs (the two ChatGPT forms), no redirect followed, a size and time bound, no private or
loopback address, the host **resolved once and the connection made to that IP** (**resolve the host once and connect to that IP**, against DNS rebinding), **a size cap before parsing**, the document's `client_id` equal to the fetched URL (**`client_id` equal to the fetched URL**), the document cached for its stated life, and `redirect_uris` in the document must equal the profile's own, byte for byte. **DCR stays out.**

**The maintainer's separate OAuth gateway for ChatGPT:** nothing in the repository or in these pages describes it, so what it contains is **UNVERIFIED**. If it exists only to give ChatGPT an OAuth front over a
server that has a bearer token, it becomes **unnecessary** once S7 and `oauth` mode work live (ChatGPT would talk to the Bridge's own authorization server); the Bridge's token is never passed to such a gateway.

## 4. The store (what S1 builds, section 7 of ADR-039)

Hashes only, `0600`, owned by the service user, a temp file + `fsync` + rename, a lock per grant, the owner on every grant from version 1, `bearer` byte for byte unchanged and everything behind `auth.mode`.
S1 builds **the store and the commands that need no running Bridge** (`cirak oauth client`, `unlock`, `list`, `revoke`); `cirak oauth pair` lists **pending requests** held by the running Bridge, so it
arrives with S2. The store needs **two security reviews** (ADR-039 section 7: mandatory per slice).

## 5. The change-over, from the console (counted)

The console has no Connections page yet (S2/S5 build it); this is the target flow and what it costs the person. Rollback is `auth.mode=bearer` as in ADR-039 section 6.

| # | Where | Step |
|---|---|---|
| 1 | console | open **Connections** |
| 2 | console | press **Create OAuth client** (the client ID and a secret are shown **once**; the Bridge keeps the hash) |
| 3-12 | claude.ai | connectors page, **+ Add**, **Add custom connector**, type the server URL, **Continue**, sign-in method **OAuth**, **Your own OAuth client**, paste the client ID, paste the secret, **Add** (10 steps; **Connect** follows) |
| 13 | claude.ai | press **Connect**: it opens `/authorize` in the browser |
| 14 | console | pick the pending request, **type the fingerprint**, press **Approve** |
| 15 | claude.ai | the connector shows connected; send one prompt to check |
| later | console | after **one hour** the Connections page shows "refreshed", after a week (ADR-039 section 6) press **Switch to OAuth only** (**DQ-A1-4**: `auth.mode` is a configuration key; changing it today needs a restart, ADR-010) |

**Counts:** 10 steps in claude.ai to add (12 with the Connect and the check; 2 more to remove the old header connector, which `both` allows to wait), **5 in the console** (open, create client, approve, look
at the refresh, switch). The old header connector keeps working in `both`. All steps are from pages read on 2026-12-26; the pages do not say what the person sees if the consent is not approved in time (UNSTATED).

## 6. DESIGN-QUESTIONs

- **DQ-A1-1 (for the maintainer; D19 exception for authentication; changes D75 item 3).** D75 chose the pairing code from a shell. **May the consent also be approved in the console** (the person types the fingerprint)? What a stolen cookie is worth today and with this path is in section 2.1: today a read-only view and no shell, with it a 90-day grant with no second factor. (a) pairing code only
  (D75); (b) console and code **with at least one of the mitigations M1 to M4** (a second factor or re-authentication on Approve, a hold, the client made from a shell); (c) console only. **Recommendation (b) only with a mitigation; otherwise (a).** The maintainer decides; this record does not.
- **DQ-A1-2 (for the planner).** The owner of a grant is the principal name, one today. **Is one ACL per owner wanted when a second person exists?** Not needed for S1. Recommendation: decide with D131's several people.
- **DQ-A1-3 (for the maintainer; D19 exception for authentication; an outbound fetch by the Bridge).** ChatGPT needs CIMD (or DCR). **May a later slice add CIMD with the two-document allowlist** (an outbound fetch, section 3)? Recommendation: yes, after S6, never DCR. Also: **which ChatGPT plan** do you have (the pages list Business and Enterprise/Edu on the web)?
- **DQ-A1-4 (for the maintainer).** `auth.mode` is changed by editing the configuration and restarting (ADR-010). **Is a restart for the last switch acceptable, or should the console switch it live?** Recommendation: a restart, once.

## 7. Not done, not verified

No code, no key, no change of D75's other items or of ADR-039's lifetimes. Nothing was run against claude.ai or ChatGPT: every vendor statement is from pages read on 2026-12-26, which show no revision date
(the claude.ai support article says only "updated over a week ago"). **UNVERIFIED:** claude.ai's behaviour on a failed refresh; whether ChatGPT's form takes a client ID and secret; whether claude.ai fetches a CIMD
document from a server that also offers a pre-registered client; the maintainer's ChatGPT plan and gateway.

**Update (task #2020, D141):** what a fresh login on Approve (M1) needs from the gate and from each provider is in `ADR-031-A4-login-through-a-generic-oidc-provider.md`: oauth2-proxy cannot check `auth_time`, so the gate would; for GitHub the pairing code stays.
