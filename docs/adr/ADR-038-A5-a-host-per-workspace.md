# ADR-038 Amendment A5: a host per workspace for VS Code and for opened ports

Date: 2026-12-24. Status: **PROPOSED** (task #1734, docs only, revised by task #1760 after the reviews #1748 (B) and #1749 (D); the status stays PROPOSED, D12). The principle is **D110 and D111**; the
decisions of **D112** (the shared parent domain; DQ-P1, DQ-P3, DQ-P5; DQ-P4 open), **D113** (Chat may open a private port, never a public one) and **D114** (a workspace may be bound to a repository by a record,
ADR-038 A6) are recorded in section 9 and change nothing in this text but what they answer. This record is the detail the maintainer and the reviewers confirm, and it changes no D-item. It writes no code. It
answers DESIGN-QUESTION 3 of ADR-031 section 12 and of ADR-038 A1 "As built: CS1" (one browser origin for every workspace) by the way D110 decided it, and it **amends ADR-031 section 12** (its
companion text is ADR-031 section 13). Where this record says "built", it means nothing yet.

**What the maintainer asked for.** From the console, and from Chat where that is safe, "open port 3000" and an address he can click; the same for VS Code; no terminal; nothing to configure per container.

**Evidence base.** Facts about Cirak are read from the code of `main` `2f77d42` (2026-12-24) and cited by file and line; facts about browsers, Traefik, ACME and DNS providers are from memory of their
documentation and are **UNVERIFIED** unless a section says it was read. Nothing was run: no Docker daemon, no container, no Traefik, no browser, no DNS record, no certificate. Every claim that needs one of
them is marked **UNVERIFIED** and has a probe in section 8.4.

## 0. Summary of what is decided here, and what the maintainer must choose

| | Decision | Refused alternative |
|---|---|---|
| Names | `<port>--<label>.<ws domain>` (a port), `code--<label>.<ws domain>` (VS Code), `pub--<token>.<ws domain>` (a public port, a random token of that publication); `<label>` is the 26 characters of the workspace id after `ws_`; one DNS level under the workspace domain (`ws.nevzatcirak.com`, D112) | friendly names; a path prefix per workspace; one host per operator; the workspace id in a public link |
| Login | A signed, **typed** **ticket** (carrying the return path) minted on a console host (behind the existing forward-auth) by a **top-level navigation only**, redeemed on the workspace host for a **host-only `__Host-` cookie** of that host; the workspace hosts carry **no identity header** | one forward-auth instance per host (a wildcard cannot have one); one domain cookie; an unsigned return path |
| Way in | Traefik wildcard router, then the console gate's new ports surface, then **one Bridge forwarder socket per opened port**, then the exec relay, then the container's own loopback | one forwarder socket for all ports with the port in the stream; a published port |
| Record | `<state_dir>/<id>/ports.json`, written only by the Bridge, changed from the console through a new **ports socket** or by a **private-only** MCP tool (D113, with a first-visit interstitial for a port Chat opened); closing, a switch or an expiry **ends the live connections** of that port | a record the harness can write; Chat opening a public port; a close that leaves open connections running |
| Public | Off by default; one port, an end time, a name that is not the workspace id, no login passed, rate and size limits; **never while the editor's `--auth none` port is reachable** (DQ-P6) | an open-ended public port |
| VS Code | Its own host `code--<label>`; `/w/<id>/` of ADR-031 section 12 goes; code-server's own `/proxy/<port>/` is refused by the gate | a path under one shared host |

**Decided since the first draft (section 9):** D112 keeps `ws.nevzatcirak.com` under the maintainer's own domain (DQ-P1), one public port in the whole Bridge (DQ-P3), the original `Host` (DQ-P5); D113 lets Chat open a
private port (DQ-P2). **Still open, for the maintainer:** DQ-P4 keep-alive on the gate's hop to a port (D96: not before the measurement), and the new DQ-P6, what a public port may reach on the container's loopback
(the editor on 8080 has `--auth none`).

## 1. Names

**Form.** One DNS label directly under the workspace domain (`console.ws_domain`, for example `ws.nevzatcirak.com`), so a single wildcard certificate `*.ws.nevzatcirak.com` covers every name: a wildcard
matches exactly one label.

```
code--<label>.<ws domain>          VS Code of the workspace
<port>--<label>.<ws domain>        a private port: 1024 to 65535, decimal, no leading zero
pub--<token>.<ws domain>           a public port (section 5): a random token of this publication, not the workspace's label
```

- **A public host does not carry the label** (task #1760, D P3-4): `pub--<token>` is **26 random base32 characters made for that publication** (130 bits), so a pasted public link does not give away the
  workspace id (a key into ADR-031's record, the editor's host name and the MCP tools), and publishing again **rotates the link**. The Bridge keeps `<state_dir>/public/<token>` (`0600`, Bridge-owned, at most
  256 bytes: the workspace id, the port and the end time), removed at the end, on stop and on delete; the gate looks a name up **by that file name only** (a name that does not match the shape is `404` first).
- **`<label>`** is the 26 base32 characters of the workspace id (`a-z`, `2-7`) without `ws_`. The id is the provider's own (`ws_` plus 26 characters, 130 random bits; `isWorkspaceID`,
  `internal/console/codegate.go:78`, which mirrors `workspace.ValidID`); the underscore of `ws_` is not a DNS character, which is why the prefix is dropped and not replaced. The gate rebuilds the id as
  `ws_` + label and asks the Bridge's record about **that**; the label is a key and nothing else (ADR-031 invariant 5).
- **Shape (one regular expression, anchored, lower-case only):** `^(((code|[1-9][0-9]{3,4})--[a-z2-7]{26})|(pub--[a-z2-7]{26}))\.<ws domain>$`. The host is compared byte-exact after the same rules as ADR-031 section 2
  (exactly one `Host`, no port, no trailing dot, no upper case); a port above 65535, below 1024 or with a leading zero does not match. Longest name: `65535--` + 26 = 32 characters, under the 63 of a
  label. The `--` sits at positions 5 and 6 (or 6 and 7, or 4 and 5 for `pub--`), never at 3 and 4, so it cannot be read as an internationalised-domain `xn--` label.
- **Uniqueness and reuse.** A label is unique because an id is; **a name is never reused after a delete**, because an id is never issued twice (130 random bits). A deleted workspace's host answers
  exactly as an unknown one (section 3). This matters: a cookie, a service worker or a bookmark of a dead workspace must not meet a new one.
- **Refused: a friendly name** (`myapp`): needs a uniqueness check, can be reused after a delete (so a stale service worker or cookie meets another workspace), invites squatting and enumeration. **Refused: the
  whole id with `_` replaced by `-`** (29 characters of which three are noise). **Refused: a path prefix** (`/w/<id>/`): that is the shared origin D110 removes.
- **The port in the name** is the application's own port inside the container, not a published one. A name for a port that is not in the record is refused before anything is dialled (section 3).

## 2. Cookies and origins

### 2.1 What the hosts are to each other

The hosts `A.<ws domain>` and `B.<ws domain>` are **different origins** (scheme, host and port differ) and **the same site** (one registrable domain), and the ws domain may or may not share a registrable domain
with the console (D112: it does, `ws.nevzatcirak.com` under `nevzatcirak.com`). Three consequences drive everything below:

1. **`SameSite=Lax` does not separate siblings.** SameSite compares sites, not origins: a cookie with `Lax` set for `B` is sent on a cross-origin `fetch`, a form `POST` or a WebSocket made from a page of
   `A`, because both are the same site. (Browser behaviour from memory of the SameSite and Fetch Metadata specifications: **UNVERIFIED** here, and probe P7 of section 8.4 settles it in the maintainer's
   browser.) What separates them is the **origin check** and **Fetch Metadata**, which the gate enforces (2.3).
2. **A page can set a cookie for the parent domain** (`Set-Cookie: x=1; Domain=ws.example.com`, or from a script) unless the parent is a public suffix. That cookie is sent to every sibling and, if the ws domain
   is under the console's registrable domain and the cookie names it, to the console and everything else on that domain. This is **cookie tossing** (shadowing a cookie of the same name) and **inbound
   leakage** (the application receives cookies another service set for the parent).
3. **The login must be a cookie that a sibling cannot set or shadow.** The `__Host-` prefix is the browser's rule for that: such a cookie is accepted only with `Secure`, `Path=/` and **no `Domain`**, so it
   is bound to the exact host, and a `Domain` cookie of the same name is refused. (Cookie prefixes: from memory of RFC 6265bis, **UNVERIFIED**; probe P6.)

### 2.2 How the login is carried (decided; hardened by task #1760 after R1737-B P2-2 and R1737-D P2-1 and P2-2)

There is no `oauth2-proxy` per workspace host: a wildcard cannot have one, and ADR-031 section 5 wanted a host-only cookie per host for exactly the reason in 2.1. So the workspace hosts do **not** use
forward-auth and carry **no identity header**; identity is a cookie that the gate itself signs.

**The path rule (one rule, run twice).** A return path `n` is accepted only if it is a **whole path**: it starts with exactly one `/`, its second character is not `/` or `\`, it holds no byte below 0x20, no 0x7f,
no `\`, no `%0d`, `%0a`, `%00` **in any case (`%0D` too)** and no scheme (`:` before the first `/` is impossible by the first rule), and it is at most 512 bytes. `/a/b?x=1` is accepted; `//evil`, `/\evil`, `https://evil` and the empty string are not.
**Anything that fails the rule becomes `/`** (never an error that echoes it). The rule runs when the ticket is minted **and again** when it is redeemed.

1. A request reaches `H = <name>.<ws domain>` with no valid cookie. For a **top-level navigation** (`Sec-Fetch-Mode: navigate` and `Sec-Fetch-Dest: document`) the gate answers `302` to
   `https://<login host>/ws-ticket?host=H&next=<path>`; for anything else (a script, an image, a WebSocket, a request that sends no Fetch Metadata) it answers `401` with an empty body. `<login host>` is a
   console host (`console.ws_login_host`, default the first of `console.hosts`), which is **behind the existing forward-auth and the three gates of ADR-031 section 2**.
2. `GET /ws-ticket` on that console host (a new GET route of the console gate, section 13 of ADR-031) runs the three gates (Host, Origin, secret, identity pair) **and requires a top-level navigation**
   (`Sec-Fetch-Mode: navigate`, `Sec-Fetch-Dest: document`; a request without Fetch Metadata is refused: every browser the maintainer uses sends it, and an old one fails closed, not open). It then checks that
   `host` has the shape of section 1, that its workspace is in the Bridge's record **and the port or the editor is open**, and applies the path rule to `next`. Only then does it answer `302` to
   `https://H/__cirak/login?t=<ticket>`; **`n` is not in the URL**, it is inside the signed ticket. The host is **checked against the record, never echoed**: this is not an open redirect, and an unknown or
   closed name is `404` (the same answer as everywhere, 3.2). At most **10 tickets a minute per operator** (`429` after that).
3. A **ticket** is `base64url(payload) "." base64url(HMAC-SHA256(k_ticket, payload))` with `payload = {"v":1,"t":"ticket","h":H,"op":<login>,"n":<path>,"exp":<now+30 s>,"j":<16 random bytes>}`. The two keys are
   **derived from one key file** (`console.ws_key_file`, 32 random bytes or more, `0600`, opened like the gate secret's file of ADR-031 section 2; read once at start): `k_ticket = HMAC(key, "cirak-ws ticket v1")`
   and `k_cookie = HMAC(key, "cirak-ws cookie v1")`. **The decode is strict and closed**: exactly these fields, no other, each of the right type, `v` is 1, and **`t` must be `ticket` for a ticket and `cookie` for a
   cookie**, so a ticket presented as a cookie fails twice (the wrong key and the wrong type) and the reverse too. The gate keeps the **jti set** of the tickets it has seen until they expire (at most 4096,
   **expired entries removed on every insert**); a full set answers `429` with a plain page ("try again in a minute") and a second use of a ticket is refused.
4. `GET /__cirak/login?t=<ticket>` on `H` is answered **by the gate and never forwarded** (the whole prefix `/__cirak/` is the gate's: an application cannot serve under it) and, like step 2, **only for a
   top-level navigation** (otherwise `403`). It checks the signature, the type, `exp`, that `h` is byte-equal to the request's `Host`, and the jti; it runs the path rule on `n` again; then it sets
   `__Host-cirak-ws=<base64url(payload2)>.<base64url(HMAC(k_cookie, payload2))>; Secure; HttpOnly; SameSite=Lax; Path=/; Max-Age=28800` with `payload2 = {"v":1,"t":"cookie","h":H,"op":<login>,"exp":<now+8 h>}` and
   answers `302` to `n` (or `/`). At most **30 redemptions a minute per host**, failures counted (`429`).
   The cookie is **absolute 8 hours**, not sliding; when it ends the redirect of step 1 renews it without a prompt as long as the console session lives.
5. On every later request the gate checks the cookie (strict decode, type `cookie`, signature, `exp`, `h` equal to the `Host`) before it asks the record anything; the cookie is **removed from the `Cookie`
   header** before the request goes on, and the rest of the header is passed (2.4).
6. **The operator's identity is the one the console gate admitted** (`console.allowed_identities`, ADR-031 section 3) at the moment the ticket was minted; the ws surface does not re-read it. **Neither a sign-out at
   the console nor the removal of an identity from `console.allowed_identities` ends a ws cookie early** (at most 8 hours remain); the answer for both is the same: restart `cirak console serve` with a new key
   file, which ends every ws cookie at once. **A connection that is already open is closed at the cookie's `exp`** (R1737-B2 P3-1): the gate keeps the cookie's expiry with the WebSocket or event stream it accepted and closes it at that instant, so no connection outlives its 8 hours; a sign-out or the removal of an identity still ends nothing sooner than the key's rotation. Stated, not hidden.

**Why this and not the alternatives.** *One `oauth2-proxy` per host* needs a configuration and a callback per name: impossible for a wildcard. *A `Domain=<ws domain>` cookie* is readable and settable by every
sibling (2.1) and defeats the whole split. *Forward-auth on the wildcard with the console's cookie* needs that cookie to reach the ws hosts, which means a domain cookie, the thing ADR-031 section 5 refused.
*A bearer token in the URL* ends in browser history and the Referer of the application's outbound links. *An unsigned `n`* is a login CSRF: a person with a ticket of their own could hand a victim a link that
logs the victim into the attacker's session and redirects off the host (R1737-B P2-2). The ticket's one exposure is a **30-second, single-use, host-bound** value in one redirect URL: Traefik's access log may
record it (UNVERIFIED which fields; instruct the maintainer to leave the query out of the access log, section 7), and an application never sees it because the gate answers that path itself.

**What this needs from GitHub:** nothing new. The login is the console's existing session (forward-auth with the existing GitHub app), so **no new OAuth callback is registered** (section 7).

### 2.3 What a hostile application on one host can do (and what it cannot)

The application is the operator's own code (or an agent's, which a prompt injection can steer), so the assumption is **hostile**.

| It tries | Result |
|---|---|
| Read or send the **login cookie** of its own or another host | `HttpOnly`, host-only, never forwarded to the application (the gate removes it): it cannot read it. It cannot set a cookie of that name: the gate drops a `Set-Cookie` of any name that begins `__Host-cirak` and the browser refuses a `Domain` cookie with a `__Host-` name (2.1, UNVERIFIED). |
| Call `fetch`, a form `POST` or a WebSocket to **another workspace's host** from its page | Same site, so the `Lax` cookie is sent (2.1): the gate refuses on **Fetch Metadata and `Origin`**. Rule: a request whose `Sec-Fetch-Site` is `cross-site` or `same-site` is refused (`403`) unless it is a top-level navigation (`Sec-Fetch-Mode: navigate`, `Sec-Fetch-Dest: document`) by `GET` or `HEAD`; every `POST`, `PUT`, `PATCH`, `DELETE` and every upgrade needs exactly one `Origin` equal to `https://<this host>` (the CS1 rule, ADR-031 section 12). A browser that sends no Fetch Metadata is held to the `Origin` rule alone. So a sibling's script cannot make B do anything with the operator's login except load B as a **page**, which the same-origin policy then hides from A. |
| Navigate the browser to another host (top level, `GET`) | Allowed (it is a link). B sees a `GET` with its own cookie, which is every application's ordinary CSRF-on-GET question, not a new one. |
| **Toss or bomb a cookie** for the parent (`Domain=<ws domain>`, and under D112 also `Domain=nevzatcirak.com`) | The gate rewrites every `Set-Cookie` of an application: the `Domain` attribute is removed (the cookie becomes host-only), a cookie over 4 KiB or beyond the 32nd of one response is dropped. A script's `document.cookie` with a `Domain` is not under the gate's control (it never sees it). **Under D112 (the ws domain is under the console's registrable domain) a script on any workspace host, and the script of any visitor of a public port, can set `Domain=nevzatcirak.com`: that cookie reaches the console, the oauth2-proxy and every other service of the maintainer** (a cookie bomb makes their `Cookie` header oversized, so they answer `431` until the cookies are cleared; a cookie of the same name as an unprefixed one shadows it). What closes it: a `__Host-` cookie cannot be shadowed by a `Domain` cookie, so **the `__Host-` names of the console's cookies are a precondition of this surface (2.5)**; the bomb is a denial of service, not a read, and the operator clears it. |
| Reach the **console** or the oauth2-proxy of another host | Same site under D112, so the console's `Lax` cookie *is* sent on a cross-origin request from the application's page; a `GET` is unreadable (same-origin policy) and a write needs the console's exact `Origin` and the `X-Cirak-Console-Action` header (ADR-031 section 6, S5 amendment), which a page of another origin cannot send without a pre-flight the gate never answers. **The two login routes are not writes in that sense but they set a cookie or mint a ticket, so they require a top-level navigation** (2.2 steps 2 and 4): a `fetch(..., {credentials:"include"})` from a sibling's page that follows the redirect chain is refused at `/ws-ticket` and at `/__cirak/login` (probe P13). The console's cookies must be `__Host-` named (2.5), or the tossing row above applies to them. |
| **Phish**: serve a page that looks like the console's login | It runs on `…ws.<domain>`, not on `console.`; the browser's address bar is the only defence, and the ticket flow never asks the operator to type anything. Noted as a residual; the `pub-` prefix and the card (section 5) say which names are Cirak's. |
| Service worker | Scoped to its own origin; it lives as long as the browser keeps it, and the host is never reused (section 1), so it can only ever serve its own dead workspace. |

### 2.4 Request headers (what never reaches the application)

The gate builds the upstream request with `httputil.ReverseProxy.Rewrite` as in ADR-031 section 2. **Dropped, always:** `X-Cirak-Console-Gate` and every other `X-Cirak-*`; `X-Auth-Request-*`;
`X-Forwarded-*`, `Forwarded`, `X-Real-IP`, `X-Original-URL`, `X-Rewrite-URL` (client-sent copies); `Proxy-Authorization`; every header named by `Connection`; **the cookie `__Host-cirak-ws`** (the other cookies
pass, see below); `Origin` only if invalid. **Added by the gate:** `X-Forwarded-Proto: https` and `X-Forwarded-Host: <the host>` (a development server that builds absolute URLs needs them). **Passed:**
`Authorization` (the browser sends one only for the application's own prompt or script; the console's identity never travels in it), `Cookie` minus the login cookie, `Origin`, `Referer`, `Accept*`,
`Content-*`, `Range`, `If-*`, `User-Agent`, the `Sec-WebSocket-*` of a valid upgrade. **Which cookies pass.** Under D112 the ws hosts share a registrable domain with the console, so a parent-domain cookie another service set (or a script tossed) can arrive in the `Cookie` header of a workspace
request. The gate drops the login cookie and the names in `console.ws_drop_cookies` (default: the oauth2-proxy's `_oauth2_proxy*` and the console's own names); that list **cannot be complete** and the rest of the
header is the application's to treat as untrusted. With a domain of its own (a choice D112 leaves open for later) the rest of `Cookie` would be the application's own.
**Responses** of an application (a deny-list, because applications need cookies, CORS and caching, unlike the editor): dropped are `Strict-Transport-Security` (an `includeSubDomains` from an application would
bind its siblings and the parent), `Set-Cookie` of a `__Host-cirak` name, the `Domain` attribute of any other cookie (above), `Alt-Svc`, `Content-Security-Policy-Report-Only` and `Report-To` and
`NEL` (they report to a third party from the operator's hosts), `Refresh`; `Location` is passed (an application redirects within itself); the gate adds `X-Content-Type-Options: nosniff` only on its own error pages.
The editor host keeps the **allow-list** of ADR-031 section 12 unchanged.

### 2.5 The domain (D112: shared parent), the preconditions, and the Public Suffix List

- **Decided by D112: `ws.nevzatcirak.com`**, a name under the maintainer's own domain, as D110 gave it. The workspace domain is a configuration key (`console.ws_domain`), so a domain of its own stays possible
  **without a code change**; it is looked at again **before the public ports (PT11) are switched on** (D112). What a separate registrable domain would buy is written here so that look is informed: no cookie of
  the console or of anything else on `nevzatcirak.com` reaches or is set from a workspace host; the console's `Lax` cookie is cross-site; a DNS token that touches only that zone (7.2). What it costs: a second domain.
- **What the shared parent costs, stated** (R1737-B P2-1b, R1737-D P2-3): the safety of the surface is **not** "safe by the gates" alone. Two things hold only under the preconditions below, and three residuals
  stay.
  1. **Precondition (a): the console's cookies are `__Host-` named.** The oauth2-proxy cookie (`--cookie-name=__Host-...`, ADR-031 section 5 only *recommended* it; the default is `_oauth2_proxy`) **and its CSRF
     cookie** must carry the prefix, because only a `__Host-` cookie cannot be shadowed by a `Domain` cookie from a workspace page. The ws surface checks this at **three places** (the third only notices): the prepared oauth2-proxy
     text of section 7 names the flags; `cirak config check` **refuses** `console.ws_domain` unless `console.ws_console_cookies` is `host_prefixed` (the operator states it after checking; Cirak cannot read
     oauth2-proxy's configuration); and `GET /ws-ticket` **does not refuse but notices**: when the request's own `Cookie` header carries a cookie named `_oauth2_proxy` or `_oauth2_proxy_csrf` (the two default names, and only those) it writes
     one journal line ("an unprefixed oauth2-proxy cookie reached /ws-ticket"). **It does not refuse**, because a script on any workspace host can set exactly such a cookie with `Domain=nevzatcirak.com`, and a refusal would
     be a login denial of service for the whole ws surface (R1737-D2 P3-1). A name the operator chose himself is seen only by the `ws_console_cookies` declaration and by runbook probe P14, which reads the names the
     console actually sets (R1737-B2 P3-2).
  2. **Precondition (b): no public port until the maintainer has looked at DQ-P1 again** (D112): `console.ports_public` stays off, and `cirak config check` **refuses** it while the ws domain is under a console host's domain **unless it is set to the deliberate value `shared_parent_accepted`** (a plain `1` is refused there), so that a public port under D112 is an act and not a default that was forgotten (R1737-D2 P3-2). A public port lets any visitor's script run on the shared parent (the cookie bomb of 2.3 from the internet).
  3. **Residuals under D112 that no gate closes:** a cookie bomb against the console and the other services (a denial of service the operator ends by clearing cookies); tossing of any cookie of another service
     that is not `__Host-` named (the maintainer's other services, outside Cirak); the same-site relation between a workspace page and the console (the exact-`Origin` and custom-header rules stand behind it).
- **The Public Suffix List** (<https://publicsuffix.org>) is the browsers' list of names under which cookies cannot be set for the parent. Listing `ws.nevzatcirak.com` there would make every label its own site and
  stop the toss for that subtree, **but not** `Domain=nevzatcirak.com`: a cookie may not be set for a public suffix, and `nevzatcirak.com` is not one (**UNVERIFIED**, from memory of the list's rules; whether a page below a private suffix may still set a cookie for the registrable domain above it is part of probe P15). It is a pull request by the domain's owner with a `_psl` TXT record, reviewed by volunteers, on a timescale of weeks, aimed at hosting
  providers (**UNVERIFIED**: whether a personal domain is accepted). Recorded as an option, not a dependency.

## 3. The way in

### 3.1 The path of a request

```
browser -> Traefik (TLS, wildcard cert, headers middleware adds the gate secret; NO forward-auth)
        -> cirak console serve, ports surface (Host shape, secret, cookie, Fetch Metadata, record)
        -> <state_dir>/<id>/port-<n>.sock   (a Bridge-owned forwarder, SO_PEERCRED: the Bridge's uid only)
        -> Provider.relayUpstream(n)        (one exec per connection, internal/workspace/docker/upstream.go:45)
        -> cirak-ws-run relay <n>           (in cirak-ws-<id>, internal/workspace/wsrun/relay.go:39)
        -> 127.0.0.1:<n> of the container   (its own network namespace)
```

- **Order in the gate** (as ADR-031 section 12): method, host shape (`404` otherwise, no record asked), the Traefik secret (`403`), the cookie (redirect or `401`), Fetch Metadata and `Origin`, the body
  rule, **then** the record, **then** the dial. Nothing is dialled and no exec is made before the gates pass; an unauthenticated client never learns whether a name exists, because a well-formed name
  without a cookie is redirected the same way for every label.
- **No forward-auth on this router.** The identity pair of ADR-031 is not used: a router built without forward-auth that carries the secret still has **no valid cookie**, so the old residual of section 2
  ("a client supplies its own identity pair on a route without forward-auth") **does not exist on this surface**; the worst a mis-built router does is send a visitor to the console login.
- **One forwarder socket per opened port** (`port-<n>.sock`, `0600`, in the workspace's directory, made by `ListenForwarderAs`, `internal/workspace/docker/forwarder_linux.go:46`, which today takes only
  the two names `opencode.sock` and `code.sock`). Each socket dials the relay of **its own** port; the gate chooses a socket by the name it derived from the host and the record, and **no byte of the stream
  names a port**. Refused alternative: **one socket `ports.sock` with the port in-band**: a framing protocol the gate and the forwarder must both parse, and a hostile response could not be the cause but a
  bug in it would let one port's request reach another's. At most **8 ports per workspace** (so at most 8 more sockets); a socket exists only while its port is in the record and the workspace runs.

### 3.2 The relay's list becomes "the ports opened in the Bridge's record"

- **Who decides.** The Bridge, and only the Bridge: it starts a relay exec **only for a socket it opened for a recorded port**, in the container named by that workspace's id. The wrapper `cirak-ws-run
  relay <port>` has no view of the record (it runs from the read-only volume); its closed list `RelayPorts = {"4096","8080"}` (`relay.go:16`) is replaced by a **rule**: a canonical decimal (no sign, no leading
  zero, no space) from **1024 to 65535**, **not** 4096 (OpenCode), **not** 8080 (code-server), and not any port a Cirak part listens on (today none other: the agent is reached by exec, ADR-038 A3;
  the rule is **one tiny package with no dependency** (`internal/workspace/portrule`: the validity of a port and the refused set), imported by the wrapper and by the record, and **one table** pins both, so the two cannot drift (R1737-D P3-2); a test over the constants `OpenCodePort`, `CodeServerPort` and that table pins the refused set, so a part that gains a listening port fails the test until it is listed). Anything else is
  `refuse` (exit 125, nothing dialled), as today. The wrapper's host stays the fixed `127.0.0.1` and gains a **fallback to `[::1]`**, because a Node development server that listens on `localhost` may
  bind only IPv6 (**UNVERIFIED**, probe P2).
- **What stops one workspace from asking for another's port.** Nothing a workspace controls reaches the Bridge's choice: the gate maps host to id to record to socket; the socket's forwarder is bound to
  that workspace's id and execs into **that** container; the relay dials the container's **own** loopback. A process inside workspace A that runs `cirak-ws-run relay 3000` itself reaches only A's own
  loopback, where it could connect anyway. The record API (4) also refuses 4096 and 8080 and any port below 1024, so the console cannot open an OpenCode or code-server port as an application.
- **Applications on `127.0.0.1` and on `0.0.0.0`.** Both answer on the container's loopback and are reachable. An application bound **only** to the container's own non-loopback address
  (`--host <eth0 ip>`) is not, and the card says "listens on 127.0.0.1 or 0.0.0.0 only" next to the port. UNVERIFIED on a rootless daemon with the per-workspace internal network (A3 reached OpenCode on
  `0.0.0.0` through `127.0.0.1` the same way; probe P1).

### 3.3 Protocols and sizes

- **WebSocket and server-sent events.** The upgrade is served as in ADR-031 section 12 (`Upgrade: websocket` only, `Sec-WebSocket-*` passed, an exact `Origin`), plus Fetch Metadata (2.3). A response with
  `Content-Type: text/event-stream` is flushed as it arrives (`FlushInterval` -1); other responses stream with the default. **Hot reload** is a WebSocket or an event stream from the development server to
  the page: it rides the two above. The relay's idle end (`DefaultRelayIdle`, 5 minutes, `relay.go:24`) cuts a connection that carries nothing for that long; a silent HMR socket is dropped and the
  client reconnects (UNVERIFIED which clients do; probe P3).
- **Uploads.** A body is bounded at **128 MiB** (`413` above), chunked bodies allowed and counted by the same bound (a streaming `fetch` upload needs them; the editor's 32 MiB rule of CS1 stays for the editor).
- **Large answers.** No cap on a private port's response (the operator's own application); the relay and the gate stream it. The caps that remain are the connection caps below.
- **`Host` the application sees (DQ-P5).** Default: the **original** host, as CS1 does for code-server (whose WebSocket compares `Host` with `Origin`); a development server that rejects unknown hosts
  (Vite's `allowedHosts`, webpack-dev-server's `allowedHosts`: UNVERIFIED, probe P4) shows its own error page, and the card offers a per-port switch **"send `Host: localhost:<port>`"** stored in the
  record. Nothing is configured inside a container.
- **Concurrency.** The relay cap is 64 connections per workspace (`RelayCap`, `upstream.go:23`), shared by every port and the editor. The gate adds **16 concurrent requests per host** and answers `503`
  with `Retry-After: 1` above that, never a queue (ADR-023).

### 3.4 The cost of one exec per connection, and whether keep-alive is needed

Today the gate's hop sets `DisableKeepAlives` (`codegate.go:96`) so **every HTTP request is a new connection and so a new exec** (A3 section 1), and A3's UP3 decides keep-alive after a measurement
(D96: off until measured). A development page loads tens of resources (an application with a bundler: 50 to 200 requests on a cold load, **UNVERIFIED**), and the gate would make that many execs in a
burst against a cap of 64: a cold load of a modern application is likely to hit `503`. So this record says plainly: **keep-alive on the hop to a port is probably needed** (DQ-P4), and does not turn it
on, because D96 says the decision follows the numbers. **The measurement that decides it** is W7 step 3 (200 execs: latency per exec, `ExecIDs` count after the run, the daemon's memory before and after)
**plus** UP3's counter, read against this rule: if the time from `Upstream` to the first byte has a **p95 above 100 ms**, or 100 parallel execs make the daemon's CPU or memory climb past what the
host can spare, or `ExecIDs` grows without being forgotten, keep-alive is on for ports with **idle 20 s, at most 4 idle connections per host**, closed by `Stop` and `Delete` (the forwarder and the relay connection
already close then: `Provider.Stop` calls `closeForwarder`, in `internal/workspace/docker/provider.go` (cited by name, because its line moves with every change to that file), and `relayConn.Close`, `upstream.go:282`) and by a record change. Until the numbers exist, a port opened from the console carries the warning "a page that loads many files at once may be refused".

## 4. Opening and closing

- **Where the record lives.** `<state_dir>/<id>/ports.json`, mode `0600`, owner the Bridge's uid, in the workspace's own directory (`0710`, one `--x` entry for the daemon, ADR-038 A1 W7-ACL: the daemon can
  search but not list or read it). Written **only by the Bridge process**, through **one function** (PT3: the console's write path and the MCP tool both call it, nothing else writes), atomically (a temporary
  file in the same directory, `fsync`, `rename`). Strict closed shape, at most 4 KiB:
  `{"v":1,"ports":[{"port":3000,"opened":"<RFC3339>","by":"<who>","host_header":"original"|"localhost","siblings":false,"confirmed":null|"<RFC3339>","public_until":null|"<RFC3339>"}]}`, at most 8 ports; any other
  key, a duplicate port, a port outside the rule of 3.2 or a `by` outside `[A-Za-z0-9:_.-]{1,64}` (a login, or `mcp:<client>` with the client name cut to that set) makes the file **unreadable** and every port
  of that workspace closed (fail closed, logged once). The container cannot write it (no mount of `<state_dir>/<id>/` itself into the container: `BuildBody`,
  `internal/workspace/docker/body.go:71-86`, mounts only `work/`, `claude/` (and its read-only `settings.json`), the OpenCode password file and the apps volume; a change that also mounts `code/` or
  `profile/secrets` read-only (task #1742) does not touch `ports.json`, which lives in the directory itself).
- **How the gate reads it** (R1737-D P3-1). `cirak console serve` and the Bridge run as the **same uid** today (ADR-031 section 2: "the gate, the Bridge and code-server all run as the same `cirak` uid"), so the
  gate reads `<state_dir>/<id>/ports.json` and `<state_dir>/public/<token>` **directly**, read-only, with the same strict decoder (one shared function), the way `RecordTargets` already `lstat`s `code.sock`
  (`codegate.go:344`). The record is read **once per new connection** (cached for one second); it is **not** consulted again for a connection that is already open (see "Live connections"). If the console
  ever runs as another user, it asks a read-only route of the Bridge's own socket instead, with the same strictness: not built, not needed today.
- **Who may write.** (1) The **console**, through a new write family on its **own socket** `console.ports_socket` (a `0700` directory, a `0600` socket, as `profiles_socket`): `POST
  /workspaces/{id}/ports` body `{"port":3000}` (open, private); `POST /workspaces/{id}/ports/{port}/close` body `{}`; `POST /workspaces/{id}/ports/{port}/public` body `{"minutes":30}` (only when the
  feature is on, 5); `POST /workspaces/{id}/ports/{port}/private` body `{}`; `POST /workspaces/{id}/ports/{port}/settings` body `{"host_header":"localhost"}` and/or `{"siblings":true}`. Every check of the S5
  amendment applies: Host, secret, identity pair, exact `Origin`, `X-Cirak-Console-Action: 1`, `Sec-Fetch-Site: same-origin`, no query, `application/json`, 1 KiB, the body re-encoded by the gate. **The same-user
  owner gate** of ADR-040 3.1 is asked on every change as for the secret forms: a harness server running as the Bridge's own uid could otherwise write the record itself, and the harness is exactly the thing a
  prompt injection steers. Audit line (ADR-033 shape): `event=port_open|port_close|port_public|port_private|port_settings`, the operator, the workspace id, the port (not a secret), the outcome and, for a
  public change, the end time; never a path, a header or a body. `WriteTemplates` grows by five (ADR-031 section 13). The workspace must exist and be **running** for an open; a close works on a stopped one.
  (2) **Chat, by the MCP tools `workspace_port_open`, `workspace_port_close` and `workspace_ports` (list), under D113:** a **private** port only, at most 8 per workspace (the same cap), audited with
  `by=mcp:<client>`, **reached only with the console login** (2.2), and the tool returns the **address** (`https://3000--<label>.<ws domain>/`) and the words "private: needs the console login". **No tool has
  a public form, so Chat can never make a port public.** (3) Nothing else: not the harness, not the container, not a config file.
- **A port Chat opened is not simply clicked into** (R1737-D P2-4; the proposal and its residual). Under the shared parent (2.5) a page that the agent wrote runs in the operator's browser, logged in to that
  host, and is a ready-made phishing page. So the first visit to a port whose record says `by=mcp:*` and `confirmed` is `null` is answered by `GET /ws-ticket` with a **fixed gate page** (its own
  `Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'` and `X-Frame-Options: DENY`, no script; R1737-D2 P3-3) that says "**Chat (<client>) opened port 3000 of workspace <id>. It runs code an agent wrote. Open it?**" and carries a
  `POST /ws-ticket/confirm` form (a **same-origin POST** on the console host: exact `Origin`, `Sec-Fetch-Site: same-origin`, a one-time field the page holds; a hostile page cannot send it). Confirming writes
  `confirmed` (through the single writer) and the ticket flow continues; later visits are not asked again. **The residual, stated:** after the first confirmation every visit logs the operator in on a page an
  agent wrote, and the page's content is the agent's; the interstitial makes the first click a decision, not a guarantee.
- **Close and a repeated open** (R1737-D2 P3-5). **Closing removes the port's entry from the record**, so `confirmed` starts again at `null` if Chat opens that port later. **An `open` of a port that is already open is a no-op**: the entry, its `by` and its `confirmed` stay as they were and the answer says "already open", so Chat cannot reset the interstitial or take over a port the console opened.
- **Opening is not publishing.** An opened port is reachable only by the signed cookie (2.2). A port that nothing listens on gives the card's "nothing answers on this port" (the relay's one fixed line,
  "cirak-ws-run: relay: cannot reach the port", `internal/workspace/wsrun/relay.go:50`), which is also the **first signal** that an application is not running or listens on another address.
- **Live connections** (R1737-D P2-5, R1737-B P3-3). Closing a port, switching it between private and public, and the end of a public port **each close that port's forwarder socket and every connection that
  was accepted on it, and with them the relay exec of each** (the forwarder's `serve` ends both sides when either does, ADR-038 A3 section 1): a WebSocket, an event stream or a pooled keep-alive connection (DQ-P4)
  opened before the change does not survive it. The switch to private re-opens the socket afterwards, so a new request meets the cookie rule; the end of a public port leaves **no** socket. The one-second cache
  above is for **new** connections only. Test row PT6 (8.3).
- **Stop, start, delete, expiry.** *Stop:* every forwarder socket of the workspace is closed before the container stops (as the OpenCode and code forwarders are: `Provider.Stop` calls `closeForwarder`,
  `internal/workspace/docker/provider.go`, cited by name), relay connections end, the **record stays**, and a **public** port reverts to private (its `public_until` is cleared and its
  `<state_dir>/public/<token>` is removed). *Start:* the sockets of the recorded ports are opened again; nothing is dialled until a request comes. *Delete:* the directory goes with the record and the sockets; the
  name is dead for good (section 1). *Expiry:* a Bridge timer clears `public_until`, removes the token file and closes the public socket and its connections at the end time, and the gate also reads the end
  time on every **new** connection, so a missed timer cannot extend a public port.
- **A workspace made by a binding** (D114, ADR-038 A6: the console or Chat makes a workspace for a repository the Bridge has cloned, by a record in the Bridge's state) is an ordinary workspace here: it has an id,
  so the same hosts, the same record and the same rules; nothing in this record depends on how the workspace was made.
- **Suggestions, as suggestions only.** The card lists, beside the opened ports, ports the Bridge **proposes**; nothing opens without the `POST`. (a) `forwardPorts` of the repository's
  `.devcontainer/devcontainer.json` or `.devcontainer.json` under the workspace's `work/`, read by the Bridge with a no-follow, bounded (64 KiB) reader of exactly those two paths, a tolerant
  JSON-with-comments parse that keeps only integers (and the port part of `"host:port"` strings), at most 16, each through the rule of 3.2; a file that does not parse gives no suggestion
  (UNVERIFIED that every real file parses: probe P5). Untrusted content (the repository may be hostile) never reaches a command or a name; only a number. (b) **Ports seen listening:** a new wrapper subcommand
  `cirak-ws-run listening` (no argument; reads `/proc/net/tcp` and `/proc/net/tcp6` of its own container; prints decimal ports in LISTEN state, 1024 and over, not 4096 or 8080, one per line, at most 32),
  run through the same exec seam on the card's **Scan** button and at most once every 10 seconds per workspace, so a page view costs no exec.
- **The `Origin` rule and a workspace's own ports** (R1737-B P3-2, R1737-D P3-9). The exact-`Origin` rule of 2.3 refuses a call from `5173--<label>` to `3000--<label>` (same site, another origin): safe, and
  a common development setup. The port's **`siblings`** switch (default off, set on the card as "let this workspace's other ports call this one") makes the gate accept, for that port only, a request whose
  `Origin` is `https://<port'>--<this workspace's label>.<ws domain>`, **the same label and no other**, and answers its pre-flight. It does not widen anything between two workspaces; between two ports of one
  workspace the trust is already one. The card says so next to the switch, and says why a refused call was refused.

## 5. Public

**Off as a feature until `console.ports_public` is set** (default unset), and **not to be switched on before the maintainer has looked at DQ-P1 again** (D112; 2.5), and, under the shared parent, only by the value `shared_parent_accepted`: with it unset the `/public` template
answers `404`, the gate does not parse a `pub--` name (`404`), and no public socket is ever made.

- **What it is.** One port of one workspace, reachable **without a login** at `pub--<token>.<ws domain>`, until an **end time**. The name differs from the private one on purpose and **does not carry the
  workspace's label** (section 1): the private link pasted into a chat does not become public, a reader of a URL can tell, and publishing again rotates the link. **D112: one public port in the whole Bridge**
  (DQ-P3).
- **End time.** Required: `minutes` from 1 to `console.ports_public_max_minutes` (default 60; the configuration refuses a value above 1440). A new `/public` while one is active **replaces** it (not
  extends past the maximum from now). The end is enforced twice (4); at the end, and on stop or delete, the host answers `404` and its connections end.
- **A visible mark.** The console card shows a red **PUBLIC until <time>** badge on that port and the Bridge's journal has a line when it opens and closes; the response carries
  `X-Cirak-Public: until=<RFC3339>` (for a script); and the name itself says `pub--`. An application's page cannot be marked from outside without rewriting it, which the gate does not do.
- **What it passes.** **No login header, no cookie in either direction:** the request's `Cookie`, `Authorization` and everything of 2.4 are dropped, `Set-Cookie`, `Service-Worker-Allowed`,
  `Clear-Site-Data`, `Strict-Transport-Security`, `Alt-Svc` and the rest of 2.4 are dropped from the answer; `X-Robots-Tag: noindex` is added. Methods `GET`, `HEAD`, `POST`, `PUT`, `PATCH`, `DELETE`,
  `OPTIONS`; **no WebSocket upgrade**; request body at most **1 MiB**; response at most **16 MiB** (the stream is cut and the count noted); a connection lives at most 60 seconds.
- **Rate.** Per client address **20 requests per second, burst 40**; for the port **100 per second**; 16 concurrent; beyond that `429` with `Retry-After`. **The precondition for the per-client key:** the address is
  the right-most `X-Forwarded-For` value, which holds only when **Traefik is the gate's single trusted peer and nothing sits in front of Traefik** (R1737-D P3-5): behind a CDN or another proxy every client
  would share one bucket, and the per-port limit is then the only real limit; `cirak config check` cannot see that, so the runbook states it. A failure budget of ADR-031 does not apply (nothing authenticates).
- **What is logged** (one journal line per request): `event=ports_public`, workspace id, port, method, status class, response bytes, outcome. **Never** the path, the query, a header, the client address or
  a body (the client address is held in memory for the rate limit only). Refusals by rate are counted per minute, not listed.
- **What a public port can reach, and the question it raises (DQ-P6; R1737-B P2-3).** The relay dials **the container's own loopback**, so an application behind a public port that proxies to another loopback
  service exposes that service to the internet. Two such services are Cirak's own: **`127.0.0.1:8080`, code-server, which runs with `--auth none`** because its only way in was meant to be the Bridge-owned
  socket behind the gate (A1 CS1 DESIGN-QUESTION 2), and **`127.0.0.1:4096`, OpenCode**, which has its own password but is a harness server. A visitor who reaches 8080 reaches **an editor with an integrated
  terminal**, and from that terminal the profile's `/run/secrets/*` (a Claude token, a GitHub token that may reach every repository: reviewer B's P2-1 of #1745) may be readable. The text does not rely on the
  WebSocket ban (the terminal's socket is cut, an HTTP route that runs code is not ruled out: UNVERIFIED). An agent steered by a prompt injection can write such a proxy into `/work`; the operator's one act is to
  make port 3000 public. **The rule is a DESIGN-QUESTION (section 9, DQ-P6), with a recommendation, and until it is answered the feature stays off.** The three ways to close it: (a) a public port is refused while
  code-server runs in that workspace; (b) public is available only for templates without `apps.code_server`; (c) code-server listens on a Unix socket inside the container (it has `--socket`: UNVERIFIED for the
  pinned version) instead of 8080, so there is no loopback TCP port to reach. OpenCode's 4096 stays reachable in every case and is protected by its password file only.
- **The risk, stated.** A public port exposes the operator's application to the internet through the Bridge's host: its bugs, its secrets in responses, and the load. The gate limits rate and size and
  the end time limits duration; it does not make the application safe. And, under D112, a visitor's script on the public host can set `Domain=nevzatcirak.com` cookies (2.3): the cookie bomb and the tossing of
  an unprefixed cookie reach the console and the maintainer's other services from the internet. That is why 2.5 makes the `__Host-` names a precondition and holds the switch until DQ-P1 is looked at again.

## 6. VS Code on its own host

- **Name and link.** `https://code--<label>.<ws domain>/?folder=/work`; `CodeLink.BuildWorkspace` (`codegate.go:371`) builds it from an admitted id and the ws domain, never from a request.
  The ticket flow (2.2) is the same; the cookie is `__Host-cirak-ws` of that host.
- **What of `/w/<id>/` goes away.** `codeRouteTemplate = "/w/{workspace}/{path}"` (`codegate.go:27`), `matchCodePath` (the id in the path), the `console.code_hosts` list for workspaces and the
  pin that the dashboard route table names nothing under `/w/`. The editor now answers at `/` of its own host, which also removes the base-path problem of serving code-server under a prefix.
  The host's own code-server (`code.nevzatcirak.com`, ADR-031 section 5, D110 "stays as it is") is untouched, and `console.code_url` keeps its meaning for it.
- **What stays.** `RecordTargets.Resolve` (the id from the host replaces the id from the path), the socket `<state_dir>/<id>/code.sock` and its forwarder, the **request allow-list** and the
  **response allow-list** of ADR-031 section 12 (the editor's cookies and CORS stay dropped), the 32 MiB body bound, the exact-`Origin` rule for writes and upgrades, the WebSocket upgrade, the journal
  (one template, `ws_code`). The `Host` sent to code-server is the editor host (its WebSocket compares `Host` with `Origin`, `rewriteCode`).
- **Refused on the editor host: code-server's own `/proxy/<port>/` and `/absproxy/<port>/`.** They reach any port of the container's loopback from the editor's origin with the editor's trust and
  bypass the record. The gate answers `404` for those two prefixes **before** the dial (a test, and a probe P8 that code-server has them in the pinned version; whether the pinned code-server has a flag
  that turns them off is UNVERIFIED and not relied on). An application is reached only on its own host.
- **`--auth none` stays as CS1 left it** (A1 CS1 DESIGN-QUESTION 2 is not answered here): the only way in is the Bridge-owned socket behind the gate. With the ticket cookie as the one login, the editor no
  longer relies on a forward-auth session on a code host.

## 7. What the maintainer does once (prepared, **not applied**)

Nothing in this section is applied or run. The text is for `ix-deployment`.

1. **DNS.** A wildcard record `*.ws.nevzatcirak.com` (A and AAAA, or a CNAME) to the host that runs Traefik (D112: `<domain>` is `nevzatcirak.com`; the key `console.ws_domain` can name another later).
2. **Certificate.** A wildcard certificate `*.ws.<domain>` needs the **DNS-01** challenge (an HTTP challenge cannot issue a wildcard; from memory of the ACME rules, UNVERIFIED for his provider). In
   Traefik: a `certificatesResolvers.<name>.acme.dnsChallenge.provider: <his DNS provider>` and `tls.domains: main: ws.<domain>, sans: *.ws.<domain>`.
   **The token, smallest scope (R1737-B P2-1a, R1737-D P2-3).** Under D112 the names sit **inside the zone `nevzatcirak.com`**, and a DNS provider's token is usually **per zone**, so the smallest token that can
   edit `ws.nevzatcirak.com` is, by default, one that can edit **all of `nevzatcirak.com`, the console's records included**. That is not acceptable as the default. **The default is therefore a sub-zone:**
   create a zone `ws.nevzatcirak.com` of its own at the DNS provider, delegate it with `NS` records in the parent, put the wildcard record and the ACME challenge in it, and give Traefik a token that edits **only
   that zone** (for example Cloudflare's "Zone / DNS / Edit" limited to it: the provider's own wording differs, UNVERIFIED which provider he uses and whether it lets a sub-zone have its own token). **The
   alternative, with no token on the host at all:** a `CNAME _acme-challenge.ws.nevzatcirak.com` to a zone or an ACME-DNS service he controls, so Traefik can only write there; more moving parts, listed so he
   can prefer it. Either one is chosen **before the first certificate**; a zone-wide token is the **third** choice and is named as such. He puts the token in a Swarm secret and gives Traefik the **`..._FILE`**
   form of its variable (an environment variable is readable with `docker inspect`: R1737-D P3-10); **nobody asks him for it in a chat, and no worker, script or file in this repository ever holds it**.
3. **The login app's callback.** **None.** The ticket flow reuses the console's session (2.2), so the GitHub OAuth app's callback and the `oauth2-proxy` instance of the console host do not change **except for one thing the shared parent makes a precondition (2.5):
   its cookie names**: `--cookie-name=__Host-cirak-console` (and the CSRF cookie under the same prefix), `--cookie-samesite=lax`, `--cookie-secure=true`, no `--cookie-domain`. He must also make sure that
   `console.ws_login_host` (a console host) is behind forward-auth as the other console hosts are.
4. **Traefik's access log:** leave the query string out of it (or the log off) for the `ws` router; a ticket is single use and expires in 30 seconds, but a log should not hold it.
5. **Cirak's configuration keys (new, all optional; unset means the feature is off and the gate is exactly as before):**
   `console.ws_domain` (`CIRAK_CONSOLE_WS_DOMAIN`, a lower-case DNS name, which must not equal or sit under a console host), `console.ws_login_host` (default the first console host; must be in
   `console.hosts`), `console.ws_key_file` (`CIRAK_CONSOLE_WS_KEY_FILE`, `0600`), `console.ports_socket` (`CIRAK_CONSOLE_PORTS_SOCKET`), `console.ports_public` (`CIRAK_CONSOLE_PORTS_PUBLIC`, `1`
   to allow public ports, or `shared_parent_accepted` when the ws domain is under a console host's domain), `console.ports_public_max_minutes` (default 60, at most 1440), `console.ws_drop_cookies` (a list; default the oauth2-proxy and console cookie names), **`console.ws_console_cookies`** (`host_prefixed` once he has checked 2.5's precondition (a)). Each is
   guarded like the other console keys. `cirak config check` refuses a ws domain without a key file, a ports socket without a ws domain, **a ws domain without `console.ws_console_cookies: host_prefixed`**, and a public key without all of them; it **refuses** `console.ports_public: 1` while the ws domain is under a console host's domain (only `shared_parent_accepted` passes there).
6. **Prepared Traefik text** (dynamic configuration; **UNVERIFIED** against his Traefik version: the router rule syntax of `HostRegexp` differs between v2 and v3, so he adapts it):

```
http:
  routers:
    cirak-ws:
      rule: "HostRegexp(`^((code|[0-9]{4,5})--[a-z2-7]{26}|pub--[a-z2-7]{26})\\.ws\\.nevzatcirak\\.com$`)"   # v3 form; v2 uses {name:regexp}
      entryPoints: [websecure]
      tls: { certResolver: ws-dns, domains: [{ main: "ws.nevzatcirak.com", sans: ["*.ws.nevzatcirak.com"] }] }
      middlewares: [cirak-ws-secret]
      service: cirak-console-gate
  middlewares:
    cirak-ws-secret:
      headers: { customRequestHeaders: { X-Cirak-Console-Gate: "<read from the secret file, never committed>" } }
```

   The same service as the console gate (its `serversTransport` verifies the gate's certificate). **No `forwardAuth` on `cirak-ws`.** The console host's router keeps its forward-auth and gains no new rule: `/ws-ticket` is an ordinary GET of the console gate.

## 8. Threats, slices, tests and live probes

### 8.1 Threat rows

| # | Threat | Control (section) |
|---|---|---|
| TP1 | A hostile application reads or forges another host's login | host-only `__Host-` `HttpOnly` cookie, never forwarded, the gate drops a `__Host-cirak` `Set-Cookie` (2.2, 2.3) |
| TP2 | A sibling's script makes the operator's browser act on another application | Fetch Metadata plus exact `Origin` on every write and upgrade (2.3); the one residual is shadowing a same-named application cookie (2.3) |
| TP3 | Cookie tossing, a cookie bomb or inbound leakage through the parent domain, **including `Domain=nevzatcirak.com` under D112** | `Domain` removed from application cookies; **the console's `__Host-` cookie names as a precondition**, enforced by `cirak config check` and at `/ws-ticket` (2.5); the bomb is a denial of service the operator clears; public off until DQ-P1 is looked at again, and then only by `shared_parent_accepted` |
| TP4 | An application reaches the console or another service of the maintainer | same site under D112: the console's exact-`Origin` and custom-header gates, and the two login routes require a top-level navigation (2.3) |
| TP5 | Ticket theft or replay; open redirect from `/ws-ticket` | 30 s, single use, host-bound, signed; the host is checked against the record, **`n` is signed into the ticket and the path rule runs again at redemption**; the gate answers `/__cirak/` itself (2.2) |
| TP6 | A request reaches another workspace's port, or a Cirak port (4096, 8080) | host to id to record to per-port socket; exec into that container only; the record API and the wrapper refuse the Cirak ports by one shared rule (3.2) |
| TP7 | Unknown, closed, stopped or deleted names | `404` before any dial, never an oracle; names never reused (1, 3.1) |
| TP8 | A public port abused (load, malware, secrets in responses) | off by default, an end time with a maximum, one port, a name that is not the workspace id, rate and size limits, no login passed, a red badge (5) |
| TP9 | A prompt-injected agent opens ports (D113) | the owner gate, the 8-port cap, private only for Chat, audit with `by=`, no public from Chat, **a first-visit interstitial for a port Chat opened** (4) |
| TP10 | The harness writes the record itself | the same-user gate on every write; the container has no mount of the record (4) |
| TP11 | Exec-per-request exhausts the daemon or hits the cap of 64 | a per-host cap of 16 with `503`, the measurement and rule of 3.4, keep-alive only by D96's decision |
| TP12 | The ticket or a path reaches a log | single-use ticket; Traefik's query left out of the access log (7); the gate's journal has templates only (5, ADR-031 section 3) |
| TP13 | The wildcard certificate or the DNS token is stolen | **a sub-zone or a CNAME delegation by default, a zone-wide token the third choice**, held by Traefik only through a secret file, never in chat or the repository (7) |
| TP14 | An application's `Strict-Transport-Security` or `Report-To` affects siblings or reports out | dropped on the application's response (2.4) |
| TP15 | Stale cookie after sign-out or after an identity is removed; a connection that outlives its cookie | absolute 8 h, an open connection closed at the cookie's `exp`, key rotation ends all, stated (2.2) |
| TP16 | A login CSRF through an unsigned return path | `n` signed into the ticket, the path rule at mint and at redemption, fallback `/` (2.2) |
| TP17 | A ticket used as a cookie (or the reverse) | two keys derived from one file, a mandatory signed type tag, a strict closed decode (2.2) |
| TP18 | A sibling's script mints tickets or sets the login cookie silently, or fills the jti set | both routes need a top-level navigation, 10 tickets a minute per operator, 30 redemptions a minute per host, expired jtis removed on every insert, a visible `429` (2.2) |
| TP19 | A public port reaches code-server (`--auth none`) or OpenCode on the container's loopback | named in section 5; DQ-P6; public stays off until it is answered |
| TP20 | A connection outlives the port that was closed, switched or ended | closing the socket closes its accepted connections and their relay execs; the record cache is for new connections only (4) |

### 8.2 Slices (one day each; **what runs in parallel**)

| Slice | What | After |
|---|---|---|
| **PT1** | `internal/wshost`: the host shape (section 1, with `pub--<token>`) as pure functions (parse, build, reject), the label from an id and back, the table of valid and hostile names; no I/O | none |
| **PT2** | `internal/wsauth`: ticket and cookie mint and verify (HMAC with two derived keys, the type tag, the strict closed decode, `n` and its path rule, expiry, host binding, the jti set), the key-file reader; no I/O but the file | none (**parallel with PT1**) |
| **PT3** | `internal/workspace/portrule` (the one shared port rule) and `internal/workspace/ports`: the record `ports.json` and `public/<token>` (strict decode, atomic write, **the single writer function**), expiry, the `by` charset | PT1 |
| **PT5** | wrapper: `relay` uses `portrule` instead of the closed list, the `[::1]` fallback, and `listening`; the refused-set test. **The wrapper lives on the pinned read-only volume: the volume must be rebuilt and re-pinned before PT6 can run; an old wrapper refuses a new port (fail closed) and the card says so** | none (**parallel with PT1 to PT3**) |
| **PT4** | the ports socket and the five write templates, the owner gate, the audit; ADR-031 section 13 in code | PT3 |
| **PT6** | provider: one forwarder socket per recorded port, `relayUpstream(n)` from the record **for arbitrary ports only; it keeps the code-server start on first connection (task #1742) for 8080 alone**, stop/start/delete/expiry, **closing a socket closes its connections**, the 8-port cap; **its acceptance changes both layers together** (the provider's own closed list at `upstream.go:45` and the wrapper's rule), since changing the wrapper alone opens nothing | PT3, PT5 |
| **PT7** | the gate's ports surface: host shape, secret, cookie, `/ws-ticket` and `/__cirak/login` (top-level navigation only, rates), Fetch Metadata, headers and responses (2.4), the `siblings` rule, the `503` cap, WebSocket and SSE | PT1, PT2, PT6 |
| **PT8** | the editor on its own host: drop `/w/<id>/`, `/proxy/` and `/absproxy/` refused, `BuildWorkspace` | PT7 (**parallel with PT9, PT10**) |
| **PT9** | the console card: ports list, open and close, the settings switches, suggestions, the interstitial page, the public control (hidden unless on) | PT4 |
| **PT10** | the MCP tools (private only; **calls the same single writer as PT4**) | PT3 (**parallel with PT4**) |
| **PT12** | the configuration keys (`ws_domain`, `ws_login_host`, `ws_key_file`, `ports_socket`, `ws_console_cookies`, `ws_drop_cookies`, then `ports_public` and its maximum), `cirak config check` with its refusals and warnings, `docs/deploy/CONSOLE.md`, the runbook probes of 8.4 | after PT7 |
| **PT11** | public: the `pub--` surface and `public/<token>`, rate, size and time limits, the badge; **needs `console.ports_public` from PT12, DQ-P1 looked at again (D112) and DQ-P6 answered**; off by default | PT7, PT9, PT12 |

The order that gets the maintainer something to click soonest: **PT1, PT2, PT5 in parallel, then PT3, PT6, PT7, PT12 (the keys it needs), PT4, PT9** (private ports); VS Code (PT8) after, public (PT11) last.

### 8.3 Tests (written RED first in each slice)

PT1: a table of every valid shape and about forty hostile names (upper case, a port with a leading zero, 1023, 65536, `xn--`, a doubled `--`, an id with `_`, a 25- and 27-character label, a trailing dot, a port and `code` together, the bare domain, a host of another domain, `pub--` with a label that is not a token, a `pub-3000--` of the old shape). PT2: tamper each field, a ticket for another host, an expired one, a replay, **a ticket presented as a cookie and a cookie as a ticket (each refused by the type and by the key)**, a payload with an unknown field or a wrong type refused, **a return path that is `//evil`, `/\evil`, `https://evil`, over 512 bytes or holds a control byte becomes `/` at mint and again at redemption**, a key of another file; the jti set bound with eager expiry. PT3: the strict decode (extra key, duplicate, 9 ports, 4096, 8080, 1023, a symlink, a wrong mode, a wrong owner, a `by` outside its charset), the atomic write, expiry, **`portrule` and the wrapper against one table**. PT5: the rule table of the relay (every refused port, a leading zero, a sign), `[::1]` after `127.0.0.1` fails, `listening` against a `/proc/net/tcp` fixture, **the refused-set test**. PT6: a socket per recorded port and none otherwise; stop closes them and clears `public_until`; delete removes them; no byte of the stream names a port; **closing a port, switching it to private or public, and a public end each end an open connection and its relay exec (a held WebSocket-like stream is cut)**; the 8080 start is kept for 8080 only. PT7: the gate's full order (nothing asked before the gates, the cookie before the record), forged headers (identity pair, secret without a cookie, a cookie for another host, `Sec-Fetch-Site: same-site` writes), **`/ws-ticket` and `/__cirak/login` refuse anything that is not a top-level navigation, a request without Fetch Metadata included**, the per-operator and per-host rates, `/__cirak/` never forwarded, the `Set-Cookie` rewrite, `Host`, the hostile response header set, the `siblings` rule (same label only), **a connection accepted with a cookie is closed at the cookie's `exp`**, the `503` cap, a WebSocket and an event stream through the relay. PT8: `/proxy/` and `/absproxy/` refused. PT4/PT9/PT10: every check of the S5 amendment for the new templates; the owner gate; Chat has no public form; **the interstitial appears once for `by=mcp:*` and not for a console-opened port, and its confirm needs the exact `Origin`**. PT12: `cirak config check` refuses a ws domain without `ws_console_cookies: host_prefixed`, and `/ws-ticket` **does not refuse** a request that carries an unprefixed `_oauth2_proxy` cookie but writes its journal line; **`console.ports_public: 1` is refused under the shared parent and `shared_parent_accepted` passes**; close removes the entry and a second `open` is a no-op. PT11: the limits, the end time, the stop and delete cases, the key off, the token rotated by a new publication. Mutants: each gate and each rule above removed once must be killed by a named test.

### 8.4 Live probes (**none was run**; each is UNVERIFIED until it is)

P1 an application on `0.0.0.0`, one on `127.0.0.1` and one on the container's own address are reached or refused as 3.2 says (rootless daemon, internal network). P2 a Node server on `localhost` binds
`::1` only and the `[::1]` fallback reaches it. P3 a Vite HMR socket idle for 6 minutes reconnects. P4 Vite and webpack-dev-server answer `Invalid Host header` for the original host and work with the
`Host: localhost` switch. P5 real `devcontainer.json` files (with comments) parse as 4 says. P6 a `Domain` cookie with a `__Host-` name is refused by the browser used. P7 **a script on `A.<ws domain>`
`fetch`es `B.<ws domain>` with credentials and the gate refuses it on Fetch Metadata; the same from a console host under the shared domain.** P8 the pinned code-server has `/proxy/` and
`/absproxy/` and the gate refuses them. P9 the wildcard certificate issues by DNS-01 with the token of 7. P10 Traefik's access log with the query left out. P11 W7 step 3's 200 execs against the rule of 3.4.
P12 a forged identity pair, a forged secret and a stolen cookie against a mis-built router (one without the secret middleware) are all refused. **P13 a script on a workspace host `fetch`es `/ws-ticket` of the console and
`/__cirak/login` of another host with credentials and follows the redirect chain: both are refused for lack of a top-level navigation, and no cookie is stored. P14 the names of the cookies the console's
oauth2-proxy actually sets are all `__Host-` prefixed, and a script on a workspace host that sets `Domain=nevzatcirak.com` with the same name does not replace them. P15 a script on a workspace host that sets a
cookie bomb for `nevzatcirak.com` makes the console answer `431`, and clearing the cookies restores it (the stated denial of service).**

## 9. Decisions recorded, and the DESIGN-QUESTIONs that are still open

**Recorded (not changed here).** **D112** (the planner's decisions under the ADR delegation, #117, 2026-12-24; the maintainer can change them): **DQ-P1** `ws.nevzatcirak.com` first, the workspace domain a configuration key
so that a domain of its own stays possible without a code change, and the question is **looked at again before the public ports (PT11) are switched on**; **DQ-P3** one public port in the whole Bridge, 60
minutes as the maximum by default, off by default (D111); **DQ-P5** the original `Host`, with the per-port switch. **D113** (the maintainer, "as recommended", 2026-12-24; formerly **DQ-P2**): **Chat may open a
private port** (at most 8, audited, reached only with the console login); **Chat never makes a port public**. **D114** (ADR-038 A6): a workspace may be bound to a cloned repository by a record in the Bridge's
state; for this record it only means that such a workspace has an id like any other (section 4). What each decision costs under this text is in 2.3, 2.5 and 5.

**Open, for the maintainer (recommendation first):**

- **DQ-P4: keep-alive on the gate's hop to a port?** **D112: not decided; keep-alive stays off (D96) until the measurement exists, then it goes to the maintainer.** My recommendation stands: yes, after the
  measurement of 3.4 with its stated numbers, because a cold page load may otherwise reach the cap of 64.
- **DQ-P6 (new, from R1737-B P2-3): what may a public port reach on the container's loopback?** The public port's application can proxy to code-server on 8080 (`--auth none`, an editor with a terminal) and to
  OpenCode on 4096 (section 5). **Recommended:** (c) code-server on a Unix socket inside the container, as the structural answer (there is no loopback port to reach), and **until it is built, (b)**: a public port
  is refused for a template that enables `apps.code_server`; (a) refusing a public port while code-server runs is the weakest (code-server starts on the first connection, task #1742). Also the maintainer may
  prefer to keep public ports off entirely until (c) exists. Nothing in PT11 starts before this is answered.

## 10. Alternatives considered and refused (consolidated)

A path prefix per workspace (the shared origin D110 removes); a friendly name; one `oauth2-proxy` per host; a `Domain` cookie for the ws domain; a bearer in the URL; **an unsigned return path** (login CSRF);
**one key and no type tag for ticket and cookie**; **login routes that accept a `fetch`** (a sibling could log the operator's browser in silently); one `ports.sock` with the port in the stream; a published port, even on
loopback (ADR-038 7.4); an open-ended public port; **a public link that carries the workspace's id**; Chat making a port public; **a port that Chat opened and the operator reaches with one unannounced click**
(the interstitial of 4); the harness writing the record; **a close or a switch that leaves open connections running**; trusting `/proxy/<port>/` of code-server; re-using the console's identity headers on the ws hosts (a
router without forward-auth would then be a bypass); **a zone-wide DNS token as the default** (7.2).

## 11. Limitations and UNVERIFIED

This revision (task #1760) changes the text only, after the reviews #1748 and #1749; nothing was run (section 8.4 lists what must be). Browser behaviour of `SameSite`, `__Host-` and Fetch Metadata is from memory of the specifications; Traefik's rule syntax and access-log fields are from
memory and differ by version; the relay's behaviour on a rootless daemon for ports other than 4096 and 8080 is inferred from A3's reading; the cost of one exec per request is unmeasured (D96 waits for W7
step 3); whether a personal domain is accepted into the Public Suffix List is not known. The code the slices describe does not exist. The 8-port cap, the 8-hour cookie, the 128 MiB, 16 MiB and 1 MiB
bounds and the 20 requests per second are **starting values** chosen here to be small, not measured ones.

## As built: PT3, the port rule and the record (task #1812)

- **`internal/workspace/portrule`** is the one rule of 3.2, with no import at all (a test parses it): `App(p)` is 1024 to 65535 and not in the refused set; `Parse` reads a canonical decimal (one to
  five ASCII digits, no leading zero, no sign, no space); `AppText` is both, the wrapper's one check (PT5). The refused set is `{OpenCode 4096, CodeServer 8080}`, returned as a copy. **One table**,
  `internal/workspace/portrule/testdata/rule.txt` (35 rows), is read by the tests of `portrule` and of `ports`, and PT5's relay test reads the same file. A test of the docker package pins
  `OpenCodePort` and `CodeServerPort` to the rule's constants and scans every `const <Name>Port = <n>` of that package: a part that gains a listening port fails it until the rule lists it.
  `ProxyPort` (3128) is named as not a port of the workspace's own container (the egress proxy is a container of its own, 7.4).
- **`internal/workspace/ports`**: `Decode` is the one strict decoder (the provider and the gate will both call `Store.Read`): exactly the shape of section 4, each entry exactly its seven keys, no
  duplicate key at any depth, at most 4 KiB and 8 ports, every port under the rule and none twice, every time RFC 3339 in UTC to the second, `by` in `[A-Za-z0-9:_.-]{1,64}`, `host_header` one of
  `original` and `localhost`, `siblings` a literal boolean; anything else is `ErrUnreadable`, which means every port of that workspace is closed. The file is read through a directory opened
  `O_NOFOLLOW` and `openat` `O_NOFOLLOW`, and must be a regular file of the Bridge's uid, mode exactly `0600`, one link. `ByMCP` makes `mcp:<client>` with the name cut to the charset.
- **The single writer** is `Store.update` under one process lock: `Open` (an open port is a no-op that says "already", so its `by` and `confirmed` stay), `Close` (removes the entry, and the token
  file first), `Confirm`, `Settings`, `Publish`, `Unpublish`, `Stopped` (public reverts to private, opened ports stay) and `Expire` all end there; the write is a `0600` temporary file made
  `O_EXCL|O_NOFOLLOW` in the same directory, `fsync`, `renameat`, `fsync` of the directory. A test holds every write of a file of the record to those functions and finds no other non-test file of
  the repository naming `ports.json`.
- **Choices made here, inside section 4 and 5:** (1) `<state_dir>/public/<token>` is `{"v":1,"id":"ws_…","port":3000,"until":"<RFC3339>"}`, `0600`, in `public/` (`0700`, made at the first
  publication and refused when it is not the Bridge's private directory). (2) D112's one public port: `Publish` first removes every token file and clears the `public_until` of the records they
  name, writes the record, and writes the new token file **last**, so a token never names a record that does not say so. (3) An unreadable record is **never overwritten** by a change (every
  change answers `ErrUnreadable`); it stays closed until the operator removes it. (4) The package logs nothing: "logged once" of section 4 is the caller's (PT6, PT7).
- **Review fixes (FIX-1818, task #1836; R1818-E #1830 and R1818-C #1829):** (1) **Key names are exact in case at every level.** `encoding/json`'s struct decoder matches keys without
  regard to case and lets the last spelling win (`{"v":1,"ports":[],"Ports":[…]}` was read with the entry, `"portſ"` folds to `ports`), and the duplicate-key walker is exact, so neither saw it.
  The top object and each entry are now read into a map whose key set must be exactly `v`, `ports` (and the seven entry keys); a key in another case is one more key, so the
  struct that then reads an entry has no other spelling to fold. The count check is part of that and is pinned (`{…,"PORT":9999}` is a row). (2) The order "record first, token file last" is pinned by a `Publish` whose record write
  fails: no token file exists. (3) **One check of the public directory on every path** (`openPublicDir`: no link at its last element, the Bridge's uid, mode exactly `0700`): `ReadPublic`,
  `Expire`, the removals of a change and the write; before, only the write checked owner and mode. (4) The temporary files a crashed token write leaves in `public/` are not counted toward the
  64-token bound (at most 1 024 names are read at all), and `Expire`, which runs under the one lock, removes them; any other name stays. (5) **For PT4, PT7 and PT10:** `FromMCP` is "the `by`
  starts with `mcp:`", so a port Chat opens must always be written with `ByMCP` (never with a login), or it would skip the interstitial; a login spelled `mcp:x` is read as Chat's port, the
  stricter side.
- **Not wired yet:** nothing calls the store (the ports socket PT4, the provider PT6, the gate PT7 and the MCP tools PT10 will). No D-item was changed.

## As built: PT5, the wrapper's half (task #1812)

- **`cirak-ws-run relay <port>`** reaches one of the Bridge's two own ports (`RelayPorts`, `4096` and `8080`, as before) **or an application port of the rule** (`portrule.AppText`, the one
  function the record holds ports to): 3.2's closed list is widened by the rule, not replaced by it (PT5-DQ-1 below). Anything else is still `refuse`, exit 125, nothing dialled. It dials
  `127.0.0.1:<port>` and, **only when that fails**, `[::1]:<port>` (`RelayHost6`); both failing is the one fixed line and exit 1, with no address printed. A test runs the relay over every row
  of `internal/workspace/portrule/testdata/rule.txt`, the table the rule and the record are tested against.
- **`cirak-ws-run listening`** (no argument; anything else is 125) reads `/proc/net/tcp` and `/proc/net/tcp6` of the container's own network namespace and prints the local ports in
  state `0A` (LISTEN) that the rule accepts, sorted, each once, at most 32, one per line, nothing else (no address, process or inode); no readable table is exit 1 and one fixed line, an empty
  answer is exit 0. Nothing calls it yet (the card's **Scan**, PT9). **The cap keeps the 32 lowest ports, and that stays** (FIX-1818, R1818-E #1830 P3-1 on #1819): a process in the
  container that listens on 32 low ports can crowd an application out of the card's suggestions, but the list is a hint only (the record decides what opens, and the operator can type a
  port), and a "more than 32" word would change the subcommand's answer that PT9 is still to read; PT9 may ask for it then.
- **`cirak-ws-run version` prints `cirak-ws-run 2`**: the start probe (VP1) asks for exit 0 only, so an old volume still starts workspaces, and the number is how the operator tells the two
  wrappers apart. The runbook (`docs/runbooks/ADR-038-A1-docker-live-check.md` 3.3) says how to see which wrapper a volume holds, that an old one answers `relay 3000` and `listening` with
  `refused command line` and exit 125 (fail closed), and that a workspace keeps the directory its container was made with (`Start` reuses the container).
- **PT5-DQ-1 (DESIGN-QUESTION).** Section 3.2 says the closed list "is replaced by a rule" that refuses 4096 and 8080, and that the wrapper refuses them. Read literally, that would end the
  relays the Bridge uses today for OpenCode (4096) and the editor (8080, task #1742), which go through this same subcommand. PT5 keeps the two in the wrapper's closed list and refuses them
  **as application ports** (the record can never name them, PT3), which is what the rest of 3.2 asks for ("the console cannot open an OpenCode or code-server port as an application").
  Whether the editor and OpenCode should move to a subcommand of their own, so that `relay` takes application ports only, is the maintainer's choice; nothing of a D-item was changed.
- **Not changed:** the provider's own closed list (`relayUpstream`, `upstream.go:45`) still opens only 4096 and 8080, so no application port is reachable until PT6 changes both layers together.
