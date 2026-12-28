# ADR-039 S6 live check: claude.ai against the OAuth Bridge (maintainer-run)

**Nothing on this page has been run by its author.** It was written without claude.ai, a public host, a certificate or a live Bridge (task #2225). Every result stays **NOT_EXERCISED** until the maintainer runs it and records it in `docs/evidence/ADR039_S6_EVIDENCE_<date>.md`, as **verdict lines only**. Where a step names a screen of claude.ai that this page could not check, the step says **look at what the screen says and write that**.

Sources: ADR-039 sections 2 (what claude.ai documents, read 2026-12-16), 7 (S6), 10 (open items) and 11; `docs/deploy/OAUTH.md` (the change-over).

## 0. Rules

- **Never record a secret.** No access token, refresh token, authorization code, pairing code, client secret or verifier goes into a terminal capture, an issue, a PR or the evidence file. The evidence is lines such as `S6.3 PASS`, a time, and one sentence of what claude.ai showed. A screenshot of claude.ai's connector screen is fine if it shows no secret.
- Run the Bridge commands as the service user. Run them on a **throwaway** store first if you can (`/tmp/...` private directory), and your real one second.
- The Bridge must be in `auth.mode=both` while you test (the header connector keeps working, so you cannot lock yourself out), reached on **your own host over HTTPS**, not a quick tunnel.
- A step that fails is a result, not a problem: write `FAIL` and what you saw.

## 1. Before you start

```sh
cirak config check
```

- It must say `result: clean`, or only the warning `no store file yet`.
- Note the time (UTC) of every step: the audit lines are matched by time.
- Keep `cirak oauth list --store <file> --owner <name>` ready in a second terminal.

## 2. The probes

### S6.1 The documents (no login)

From any machine, with a plain HTTP client (your own, not claude.ai):

- `GET https://<host>/.well-known/oauth-protected-resource` answers 200 JSON with `resource` equal to `https://<host>/mcp`.
- `GET https://<host>/.well-known/oauth-authorization-server` answers 200 JSON with `code_challenge_methods_supported` exactly `["S256"]` and `authorization_response_iss_parameter_supported` true.
- `GET https://<host>/mcp` with no header answers 401 and a `WWW-Authenticate` that carries `resource_metadata`.

Record: PASS or FAIL for each. (Do not paste the bodies.)

### S6.2 The path-inserted metadata form (open item (a), section 10)

Watch the Bridge's log while you do S6.3. Does claude.ai request `/.well-known/oauth-protected-resource/mcp` (the RFC 9728 form for a resource with a path)? The Bridge answers it 400 today. Record: `S6.2 requested` or `S6.2 not requested`, and whether S6.3 still passed. **Do not change the boundary on the strength of this**: a new path needs the maintainer's decision (ADR-039 section 5.1).

### S6.3 The consent (the first connection)

1. `cirak oauth client --store <file> --owner <name> --redirect https://claude.ai/api/mcp/auth_callback` (the id and secret are shown once; keep them out of the evidence).
2. In claude.ai add the custom connector with `https://<host>/mcp` and "Your own OAuth client" (the id and secret).
3. claude.ai opens the consent page of your Bridge. `cirak oauth pair` lists the waiting request: **the fingerprint on the page and in the list are the same**. `cirak oauth pair <fingerprint>` prints the code; type it.
4. claude.ai shows the connector as connected, and a tool call from a chat works.

Record: `S6.3 PASS` or `FAIL`; the fingerprints matched yes or no; what claude.ai asked for that the page did not predict (a scope, a second consent, a different redirect).

### S6.4 A refresh after one hour

Leave the connector alone for **more than one hour** (the access token lives one hour; claude.ai says it refreshes proactively up to five minutes before expiry, and on a 401). Then use the connector.

- `cirak oauth list` shows the same grant with a later `last_used`.
- The audit has an `oauth_token` line with outcome `refreshed` for the grant, near the time of the refresh.

Record: `S6.4 PASS` or `FAIL`, the time between the connection and the first refresh, and whether claude.ai needed a 401 first (a `401` on `/mcp` followed by a refresh) or refreshed before it.

### S6.5 A revoke seen by claude.ai

1. `cirak oauth revoke --store <file> --owner <name> <grant-id>`.
2. Use the connector in claude.ai at once.

The Bridge refuses the revoked grant's access token on its next request (no restart). **What does claude.ai show?** The ADR calls this UNVERIFIED: a re-authorization prompt, a silent disconnect, or an error in the chat. Write exactly what you see, and whether claude.ai tried the refresh token (the audit shows `oauth_token` with reason `revoked` or `unknown`).

Record: `S6.5` and one sentence.

### S6.6 A failed refresh (`invalid_grant`)

This is the case the ADR could not read from the documentation: the Bridge answers `invalid_grant` to a refresh token that is no longer valid. Revoking the grant (S6.5) and letting claude.ai refresh is one way to cause it; a refresh token presented after its replacement (a second client using an old token) is the other, and revokes the whole grant.

Write what claude.ai shows when its refresh gets `invalid_grant`, whether it asks to connect again by itself, and whether the connector then works after a new consent. If S6.5 already showed this, write `same as S6.5`.

### S6.7 The lifetimes claude.ai applies

The Bridge sends `expires_in` 3600 (one hour; ADR-039 section 9). From S6.3 and S6.4 write down only what you **observed** claude.ai doing: does it ask for a new token sooner than one hour, or does it keep working longer than the grant lives? A lifetime the page of claude.ai names but you did not see is not a result.

### S6.8 The grant limit

A single owner may hold at most **3 live grants**. Make a fourth connection and write the answer you see (the Bridge's `/token` answers `invalid_grant`; what does claude.ai show?). Then revoke the extra ones.

### S6.9 The change to `oauth`

When S6.3 to S6.6 pass: follow `docs/deploy/OAUTH.md` section 2 (`auth.mode=oauth`, no static token). Use the connector once more. Record: `S6.9 PASS` or `FAIL`, and that the old header connector is refused (`401`).

### S6.10 The way back

After S6.9, go back as `docs/deploy/OAUTH.md` section 3 says (token file kept, `token.file` named again, `cirak token rotate`, `cirak restart`, the header connector added again with the new token). Use the header connector once. Record: `S6.10 PASS` or `FAIL`, and the step that did not work as the page says (the page is the thing under test).

## 3. What to do with the results

- Put every verdict line in `docs/evidence/ADR039_S6_EVIDENCE_<date>.md` and send it to the planner.
- Anything the ADR calls UNVERIFIED (the refresh failure, the lifetimes, the path-inserted form) is settled only by a line here. The quarter-year figure of the ADR (section 9) is relied on only after S6.4 and S6.6 are in.
- If S6.3 fails, nothing about the header connector changed: delete the OAuth connector in claude.ai, and tell the planner what the Bridge's audit showed (`oauth_authorize`, `oauth_token` lines and their outcomes).
