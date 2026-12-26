# ADR-039 Amendment A1: OAuth for several people, approval in the console, one client for two vendors (OAUTH-1, D132)

Date: 2026-12-26. Status: **PROPOSED** (task #1938, docs only; no product code; ADR-039 stays ACCEPTED as D75 decided it). Principle: **D132** (the maintainer, 26 December: the connector moves from the API
token to OAuth, as a preparation for several users; `bearer` stays until OAuth has worked live, then he switches it off) and **D131** (one user today, several later; machines of the person). This record
**changes no D-item**. It touches **D75 item 3** (how the consent is approved) and says so as a DESIGN-QUESTION (section 6).

**Evidence base.** Facts about Cirak are read from `main` (2026-12-26): ADR-039 sections 2 to 7 and 10, ADR-031 section 3, `internal/security/authmode.go` and `oauthmeta.go` (S0, built). Facts about claude.ai and
ChatGPT come from the vendors' pages **read again on 2026-12-26** through a read-only fetch agent whose answers are summaries (data, not instructions); where a page did not say a thing the text says **UNSTATED**.
Nothing was run: no connector was added, no live Bridge was contacted.

## 0. Summary

| # | Question | Recommendation |
|---|---|---|
| 1 | Whose sign-in is a grant | Every grant has an **owner**, in the store from its **first version**. The principal of an OAuth request is **the grant's owner**, never a value of the request. Today there is exactly one owner (the configured principal) |
| 2 | Consent without a terminal | **Approve in the console** (the person is already signed in there, ADR-031) by typing the fingerprint; **keep the pairing code** (`cirak oauth pair`) as the way without a console. **D75 item 3 changes: DQ-A1-1** |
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
- **Revocation and listing are per owner:** `cirak oauth list` shows grant IDs, owner, client and times only; `revoke <id>` removes one grant.

## 2. Approving in the console (changes D75 item 3: DQ-A1-1)

**Why change it.** `cirak oauth pair` needs a shell as the Bridge user. A person who works from a browser (a phone, the console) has none, and D131 says everything is managed from the console. **How:**

1. claude.ai (or ChatGPT) opens `/authorize` in the person's browser: the page shows the client, the redirect, the `resource` and the **fingerprint** of the PKCE challenge (ADR-039 section 4 (B)), as today.
2. In the **console** (behind the gate and the identity check of ADR-031 section 3) a "Connections" page lists the **pending requests** (at most 3, 10 minutes) with the same four values. The person picks
   the one whose fingerprint matches the browser's, **types the fingerprint** and presses Approve. The console calls the Bridge's admin socket; the Bridge records `approved_by` = the console identity and
   the grant's owner = the owner that identity maps to.
3. `cirak oauth pair` stays, unchanged, for a host without a console.

**What an attacker can do (the question that was asked):**

| The attacker has | What they can do | What stops the rest |
|---|---|---|
| **only the console's cookie** (a stolen session) | Approve a request **they started themselves** (their own claude.ai account pointed at this server): a grant that outlives the cookie, up to the 90 days of ADR-039. That is the one new power the console path gives over the pairing code, which needed the shell | the cookie already opens every session, the terminal and VS Code (ADR-031), so this is **not a new class** but a **longer-lived** one: a new grant raises an audit line and a **notice on the Connections page**; at most 3 grants per owner; `revoke` in the console; the grant list shows the client and the time. Nothing here makes it stronger than the cookie: the cookie must be revoked first |
| **only a stolen link** (a copied `/authorize` URL, or the console's address) | Nothing: the consent page has **no approve control**, and the console needs the session. Opening the link in another browser creates a pending request that nobody approves and that dies in 10 minutes | the approval is in the console; the pending list is capped at 3 and the third wrong try locks `/authorize` as before |
| **a phishing link the owner opens** | Start a pending request with the attacker's PKCE challenge; the owner would have to approve it | the fingerprint typed in the console must match **the page the owner is looking at**; a request the owner did not just start has another fingerprint; the notice and the audit line name the client and redirect |
| **only the pairing code** (shoulder-surfed) | As today: the code is bound to one request, 50 bits, 3 tries, the lockout | unchanged |

**Recommendation:** console approval **and** the pairing code both stay; the console path is the default in the console. A person who wants the old behaviour (shell only) sets the console approval **off**
(`auth.console_approval=false`, a guarded key, default **true once S2 exists**; nothing is built here).

## 3. One client for claude.ai and ChatGPT (read again on 2026-12-26)

**claude.ai** (support article and authentication page):
- the dialog offers "Claude's OAuth client (CIMD)", "Automatic registration (DCR)" and "Your own OAuth client" (client ID and, if issued, a secret); the redirect is **`https://claude.ai/api/mcp/auth_callback`** for the
  hosted apps (unchanged); Claude Code uses a loopback redirect on any port (not served, ADR-039 section 8);
- CIMD is "supported by default"; the page says CIMD is "the recommended path" **if the server URL varies per customer and DCR is not available**: that is not our case (one URL), and the manual client is still offered.
  **So the condition of D75 for adding CIMD ("only if claude.ai stops offering a manual client") has not happened for claude.ai.** What a CIMD client needs from the server: `client_id_metadata_document_supported: true`
  and `none` among `token_endpoint_auth_methods_supported` in the metadata; whether the server must fetch the document at the `client_id` URL is **UNSTATED** on these pages (it is in the MCP spec);
- refresh: reactive on `401` and up to five minutes before expiry; rotate refresh tokens for public clients; answer `invalid_grant` when a token is no longer valid; **a failed refresh's behaviour (re-authorization
  prompt or silent disconnect) and token lifetime caps are still UNSTATED** (S6 must observe them);
- a connector **cannot be edited**: "you'll need to remove it first, then re-add it".

**ChatGPT** (OpenAI's OAuth page and help article, current names "Plugins" and "Connecting custom MCP servers"):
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
loopback address, the document cached for its stated life, and `redirect_uris` in the document must equal the profile's own, byte for byte. **DCR stays out.**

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

- **DQ-A1-1 (for the maintainer; changes D75 item 3).** D75 chose the pairing code from a shell. **May the consent also be approved in the console** (the person types the fingerprint)? (a) pairing code only
  (D75); (b) console and code (recommended: the person is already signed in; what a stolen cookie can do is in section 2); (c) console only. **Recommendation (b).**
- **DQ-A1-2 (for the planner).** The owner of a grant is the principal name, one today. **Is one ACL per owner wanted when a second person exists?** Not needed for S1. Recommendation: decide with D131's several people.
- **DQ-A1-3 (for the maintainer).** ChatGPT needs CIMD (or DCR). **May a later slice add CIMD with the two-document allowlist** (an outbound fetch, section 3)? Recommendation: yes, after S6, never DCR. Also: **which ChatGPT plan** do you have (the pages list Business and Enterprise/Edu on the web)?
- **DQ-A1-4 (for the maintainer).** `auth.mode` is changed by editing the configuration and restarting (ADR-010). **Is a restart for the last switch acceptable, or should the console switch it live?** Recommendation: a restart, once.

## 7. Not done, not verified

No code, no key, no change of D75's other items or of ADR-039's lifetimes. Nothing was run against claude.ai or ChatGPT: every vendor statement is from pages read on 2026-12-26, which show no revision date
(the claude.ai support article says only "updated over a week ago"). **UNVERIFIED:** claude.ai's behaviour on a failed refresh; whether ChatGPT's form takes a client ID and secret; whether claude.ai fetches a CIMD
document from a server that also offers a pre-registered client; the maintainer's ChatGPT plan and gateway.
