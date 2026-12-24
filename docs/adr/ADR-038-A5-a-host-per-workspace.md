# ADR-038 Amendment A5: a host per workspace for VS Code and for opened ports

Date: 2026-12-24. Status: **PROPOSED** (task #1734, docs only; the principle is **D110 and D111**, decided 2026-12-24 on #117; this record is the detail the maintainer and the reviewers confirm, and it
changes no D-item). It writes no code. It answers DESIGN-QUESTION 3 of ADR-031 section 12 and of ADR-038 A1 "As built: CS1" (one browser origin for every workspace) by the way D110 decided it, and it
**amends ADR-031 section 12** (its companion text is ADR-031 section 13). Where this record says "built", it means nothing yet.

**What the maintainer asked for.** From the console, and from Chat where that is safe, "open port 3000" and an address he can click; the same for VS Code; no terminal; nothing to configure per container.

**Evidence base.** Facts about Cirak are read from the code of `main` `2f77d42` (2026-12-24) and cited by file and line; facts about browsers, Traefik, ACME and DNS providers are from memory of their
documentation and are **UNVERIFIED** unless a section says it was read. Nothing was run: no Docker daemon, no container, no Traefik, no browser, no DNS record, no certificate. Every claim that needs one of
them is marked **UNVERIFIED** and has a probe in section 8.4.

## 0. Summary of what is decided here, and what the maintainer must choose

| | Decision | Refused alternative |
|---|---|---|
| Names | `<port>--<label>.<ws domain>` (a port), `pub-<port>--<label>.<ws domain>` (a public port), `code--<label>.<ws domain>` (VS Code); `<label>` is the 26 characters of the workspace id after `ws_`; one DNS level under the workspace domain | friendly names; a path prefix per workspace; one host per operator |
| Login | A signed **ticket** minted on a console host (behind the existing forward-auth) and redeemed on the workspace host for a **host-only `__Host-` cookie** of that host; the workspace hosts carry **no identity header** | one forward-auth instance per host (a wildcard cannot have one); one domain cookie |
| Way in | Traefik wildcard router, then the console gate's new ports surface, then **one Bridge forwarder socket per opened port**, then the exec relay, then the container's own loopback | one forwarder socket for all ports with the port in the stream; a published port |
| Record | `<state_dir>/<id>/ports.json`, written only by the Bridge, changed from the console through a new **ports socket** or by a **private-only** MCP tool | a record the harness can write; Chat opening a public port |
| Public | Off by default; one port, an end time, a distinct host name, no login passed, rate and size limits | an open-ended public port |
| VS Code | Its own host `code--<label>`; `/w/<id>/` of ADR-031 section 12 goes; code-server's own `/proxy/<port>/` is refused by the gate | a path under one shared host |

**DESIGN-QUESTIONs for the maintainer (recommendation first; section 9):** DQ-P1 a separate registrable domain for workspaces; DQ-P2 whether the MCP tool may open a **private** port; DQ-P3 how many public
ports at once; DQ-P4 keep-alive on the gate's hop to a port (it touches D96); DQ-P5 which `Host` header an application sees.

## 1. Names

**Form.** One DNS label directly under the workspace domain (`console.ws_domain`, for example `ws.nevzatcirak.com`), so a single wildcard certificate `*.ws.nevzatcirak.com` covers every name: a wildcard
matches exactly one label.

```
code--<label>.<ws domain>          VS Code of the workspace
<port>--<label>.<ws domain>        a private port: 1024 to 65535, decimal, no leading zero
pub-<port>--<label>.<ws domain>    a public port (section 5)
```

- **`<label>`** is the 26 base32 characters of the workspace id (`a-z`, `2-7`) without `ws_`. The id is the provider's own (`ws_` plus 26 characters, 130 random bits; `isWorkspaceID`,
  `internal/console/codegate.go:78`, which mirrors `workspace.ValidID`); the underscore of `ws_` is not a DNS character, which is why the prefix is dropped and not replaced. The gate rebuilds the id as
  `ws_` + label and asks the Bridge's record about **that**; the label is a key and nothing else (ADR-031 invariant 5).
- **Shape (one regular expression, anchored, lower-case only):** `^(code|(pub-)?([1-9][0-9]{3,4}))--([a-z2-7]{26})\.<ws domain>$`. The host is compared byte-exact after the same rules as ADR-031 section 2
  (exactly one `Host`, no port, no trailing dot, no upper case); a port above 65535, below 1024 or with a leading zero does not match. Longest name: `pub-65535--` + 26 = 37 characters, under the 63 of a
  label. The `--` sits at positions 5 and 6 (or 6 and 7, or 9 and 10), never at 3 and 4, so it cannot be read as an internationalised-domain `xn--` label.
- **Uniqueness and reuse.** A label is unique because an id is; **a name is never reused after a delete**, because an id is never issued twice (130 random bits). A deleted workspace's host answers
  exactly as an unknown one (section 3). This matters: a cookie, a service worker or a bookmark of a dead workspace must not meet a new one.
- **Refused: a friendly name** (`myapp`): needs a uniqueness check, can be reused after a delete (so a stale service worker or cookie meets another workspace), invites squatting and enumeration. **Refused: the
  whole id with `_` replaced by `-`** (29 characters of which three are noise). **Refused: a path prefix** (`/w/<id>/`): that is the shared origin D110 removes.
- **The port in the name** is the application's own port inside the container, not a published one. A name for a port that is not in the record is refused before anything is dialled (section 3).

## 2. Cookies and origins

### 2.1 What the hosts are to each other

The hosts `A.<ws domain>` and `B.<ws domain>` are **different origins** (scheme, host and port differ) and **the same site** (one registrable domain), and the ws domain may or may not share a registrable domain
with the console (DQ-P1). Three consequences drive everything below:

1. **`SameSite=Lax` does not separate siblings.** SameSite compares sites, not origins: a cookie with `Lax` set for `B` is sent on a cross-origin `fetch`, a form `POST` or a WebSocket made from a page of
   `A`, because both are the same site. (Browser behaviour from memory of the SameSite and Fetch Metadata specifications: **UNVERIFIED** here, and probe P7 of section 8.4 settles it in the maintainer's
   browser.) What separates them is the **origin check** and **Fetch Metadata**, which the gate enforces (2.3).
2. **A page can set a cookie for the parent domain** (`Set-Cookie: x=1; Domain=ws.example.com`, or from a script) unless the parent is a public suffix. That cookie is sent to every sibling and, if the ws domain
   is under the console's registrable domain and the cookie names it, to the console and everything else on that domain. This is **cookie tossing** (shadowing a cookie of the same name) and **inbound
   leakage** (the application receives cookies another service set for the parent).
3. **The login must be a cookie that a sibling cannot set or shadow.** The `__Host-` prefix is the browser's rule for that: such a cookie is accepted only with `Secure`, `Path=/` and **no `Domain`**, so it
   is bound to the exact host, and a `Domain` cookie of the same name is refused. (Cookie prefixes: from memory of RFC 6265bis, **UNVERIFIED**; probe P6.)

### 2.2 How the login is carried (decided)

There is no `oauth2-proxy` per workspace host: a wildcard cannot have one, and ADR-031 section 5 wanted a host-only cookie per host for exactly the reason in 2.1. So the workspace hosts do **not** use
forward-auth and carry **no identity header**; identity is a cookie that the gate itself signs.

1. A request reaches `H = <name>.<ws domain>` with no valid cookie. For a top-level navigation (`Sec-Fetch-Mode: navigate` and `Sec-Fetch-Dest: document`, or an `Accept` that lists `text/html` when the
   browser sends no Fetch Metadata) the gate answers `302` to `https://<login host>/ws-ticket?host=H&next=<path>`; for anything else (a script, an image, a WebSocket) it answers `401` with an empty body.
   `<login host>` is a console host (`console.ws_login_host`, default the first of `console.hosts`), which is **behind the existing forward-auth and the three gates of ADR-031 section 2**.
2. `GET /ws-ticket` on that console host (a new GET route of the console gate, section 13 of ADR-031) runs the three gates (Host, Origin, secret, identity pair), then checks that `host` has the shape of
   section 1, that its workspace is in the Bridge's record **and the port or the editor is open**, and that `next` is a path (starts with one `/`, no second `/`, no backslash, no control character, at most
   512 bytes). Only then does it answer `302` to `https://H/__cirak/login?t=<ticket>&n=<next>`. The host is **checked against the record, never echoed**: this is not an open redirect, and an unknown or
   closed name is `404` (the same answer as everywhere, 3.2).
3. A **ticket** is `base64url(payload) "." base64url(HMAC-SHA256(key, payload))` with `payload = {"v":1,"h":H,"op":<login>,"exp":<now+30 s>,"j":<16 random bytes>}`. The key is a file
   (`console.ws_key_file`, 32 random bytes or more, `0600`, opened like the gate secret's file of ADR-031 section 2; read once at start). The gate keeps the **jti set** of the tickets it has seen until they
   expire (at most 4096; a full set refuses new tickets) and refuses a second use.
4. `GET /__cirak/login` on `H` is answered **by the gate and never forwarded** (the whole prefix `/__cirak/` is the gate's: an application cannot serve under it). It checks the signature, `exp`, that `h` is
   byte-equal to the request's `Host`, and the jti; then it sets
   `__Host-cirak-ws=<base64url(payload2)>.<base64url(HMAC)>; Secure; HttpOnly; SameSite=Lax; Path=/; Max-Age=28800` with `payload2 = {"v":1,"h":H,"op":<login>,"exp":<now+8 h>}` and answers `302` to `n`.
   The cookie is **absolute 8 hours**, not sliding; when it ends the redirect of step 1 renews it without a prompt as long as the console session lives.
5. On every later request the gate checks the cookie (signature, `exp`, `h` equal to the `Host`) before it asks the record anything; the cookie is **removed from the `Cookie` header** before the request goes
   on, and the rest of the header is passed (2.4).
6. **The operator's identity is the one the console gate admitted** (`console.allowed_identities`, ADR-031 section 3) at the moment the ticket was minted; the ws surface does not re-read it. **Sign-out at the
   console does not end a ws cookie early** (at most 8 hours remain); an operator who wants it gone restarts `cirak console serve` with a new key file, which ends every ws cookie at once. Stated, not hidden.

**Why this and not the alternatives.** *One `oauth2-proxy` per host* needs a configuration and a callback per name: impossible for a wildcard. *A `Domain=<ws domain>` cookie* is readable and settable by every
sibling (2.1) and defeats the whole split. *Forward-auth on the wildcard with the console's cookie* needs that cookie to reach the ws hosts, which means a domain cookie, the thing ADR-031 section 5 refused.
*A bearer token in the URL* ends in browser history and the Referer of the application's outbound links. The ticket's one exposure is a **30-second, single-use, host-bound** value in one redirect URL:
Traefik's access log may record it (UNVERIFIED which fields; instruct the maintainer to leave the query out of the access log, section 7), and an application never sees it because the gate answers that path itself.

**What this needs from GitHub:** nothing new. The login is the console's existing session (forward-auth with the existing GitHub app), so **no new OAuth callback is registered** (section 7).

### 2.3 What a hostile application on one host can do (and what it cannot)

The application is the operator's own code (or an agent's, which a prompt injection can steer), so the assumption is **hostile**.

| It tries | Result |
|---|---|
| Read or send the **login cookie** of its own or another host | `HttpOnly`, host-only, never forwarded to the application (the gate removes it): it cannot read it. It cannot set a cookie of that name: the gate drops a `Set-Cookie` of any name that begins `__Host-cirak` and the browser refuses a `Domain` cookie with a `__Host-` name (2.1, UNVERIFIED). |
| Call `fetch`, a form `POST` or a WebSocket to **another workspace's host** from its page | Same site, so the `Lax` cookie is sent (2.1): the gate refuses on **Fetch Metadata and `Origin`**. Rule: a request whose `Sec-Fetch-Site` is `cross-site` or `same-site` is refused (`403`) unless it is a top-level navigation (`Sec-Fetch-Mode: navigate`, `Sec-Fetch-Dest: document`) by `GET` or `HEAD`; every `POST`, `PUT`, `PATCH`, `DELETE` and every upgrade needs exactly one `Origin` equal to `https://<this host>` (the CS1 rule, ADR-031 section 12). A browser that sends no Fetch Metadata is held to the `Origin` rule alone. So a sibling's script cannot make B do anything with the operator's login except load B as a **page**, which the same-origin policy then hides from A. |
| Navigate the browser to another host (top level, `GET`) | Allowed (it is a link). B sees a `GET` with its own cookie, which is every application's ordinary CSRF-on-GET question, not a new one. |
| **Toss a cookie** for the parent (`Domain=<ws domain>`) at its siblings | The gate rewrites every `Set-Cookie` of an application: the `Domain` attribute is removed (the cookie becomes host-only), a cookie over 4 KiB or beyond the 32nd of one response is dropped. A script's `document.cookie` with a `Domain` is not under the gate's control (it never sees it); it can shadow a sibling application's cookie of the **same name**. That is the one residual left between two applications of one operator; it is closed by the browser only if the ws domain is a public suffix (2.5). |
| Reach the **console** or the oauth2-proxy of another host | With a ws domain in a **separate** registrable domain (DQ-P1 recommendation): cross-site, so the console's `Lax` cookie is not sent and the gate's exact-`Origin` rule stands behind it. Under the console's **own** registrable domain: same site, so the `Lax` cookie *is* sent on a cross-origin request from the application's page; a `GET` is unreadable (same-origin policy) and a write needs the console's exact `Origin` and the `X-Cirak-Console-Action` header (ADR-031 section 6, S5 amendment), which a page of another origin cannot send without a pre-flight the gate never answers. The console's cookies are `__Host-` (ADR-031 section 5), so they cannot be shadowed. Safe by the gates, but one rule fewer between them. |
| **Phish**: serve a page that looks like the console's login | It runs on `…ws.<domain>`, not on `console.`; the browser's address bar is the only defence, and the ticket flow never asks the operator to type anything. Noted as a residual; the `pub-` prefix and the card (section 5) say which names are Cirak's. |
| Service worker | Scoped to its own origin; it lives as long as the browser keeps it, and the host is never reused (section 1), so it can only ever serve its own dead workspace. |

### 2.4 Request headers (what never reaches the application)

The gate builds the upstream request with `httputil.ReverseProxy.Rewrite` as in ADR-031 section 2. **Dropped, always:** `X-Cirak-Console-Gate` and every other `X-Cirak-*`; `X-Auth-Request-*`;
`X-Forwarded-*`, `Forwarded`, `X-Real-IP`, `X-Original-URL`, `X-Rewrite-URL` (client-sent copies); `Proxy-Authorization`; every header named by `Connection`; **the cookie `__Host-cirak-ws`** (the other cookies
pass, see below); `Origin` only if invalid. **Added by the gate:** `X-Forwarded-Proto: https` and `X-Forwarded-Host: <the host>` (a development server that builds absolute URLs needs them). **Passed:**
`Authorization` (the browser sends one only for the application's own prompt or script; the console's identity never travels in it), `Cookie` minus the login cookie, `Origin`, `Referer`, `Accept*`,
`Content-*`, `Range`, `If-*`, `User-Agent`, the `Sec-WebSocket-*` of a valid upgrade. **Which cookies pass** depends on DQ-P1: with a separate domain no other service's cookie exists on these hosts, so the
rest of `Cookie` is the application's own; under the console's domain a parent-domain cookie of another service would reach the application, and the gate would additionally drop a configured list of names
(`console.ws_drop_cookies`, default the oauth2-proxy cookie names) which cannot be complete: that is the cost of the shared domain.
**Responses** of an application (a deny-list, because applications need cookies, CORS and caching, unlike the editor): dropped are `Strict-Transport-Security` (an `includeSubDomains` from an application would
bind its siblings and the parent), `Set-Cookie` of a `__Host-cirak` name, the `Domain` attribute of any other cookie (above), `Alt-Svc`, `Content-Security-Policy-Report-Only` and `Report-To` and
`NEL` (they report to a third party from the operator's hosts), `Refresh`; `Location` is passed (an application redirects within itself); the gate adds `X-Content-Type-Options: nosniff` only on its own error pages.
The editor host keeps the **allow-list** of ADR-031 section 12 unchanged.

### 2.5 The domain, and the Public Suffix List

- **A separate registrable domain for workspaces (DQ-P1, recommended)** means no cookie of the console or of any other service of the maintainer is ever sent to, or settable from, a workspace host, the
  console's `Lax` cookie is cross-site, and the DNS token of 7.2 only touches that zone. It costs a second domain (a yearly fee and a registrar login), a second DNS zone, and one more certificate, and the
  address he clicks is longer to remember than `ws.nevzatcirak.com`. It is a recommendation, not a requirement: this design is safe by its gates on either choice, and section 2.3 names the one rule
  fewer under the shared domain.
- **The Public Suffix List** (<https://publicsuffix.org>) is the browsers' list of names under which cookies cannot be set for the parent. Listing `ws.<domain>` there would make every label its own site
  and close the residual of 2.3 completely. It is a pull request by the domain's owner with a `_psl` TXT record as proof, reviewed by volunteers, on a timescale of weeks, and it is aimed at hosting
  providers (**UNVERIFIED**: whether a personal domain is accepted). Recorded as an option the maintainer may pursue; **nothing here depends on it**.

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
  a test over the constants `OpenCodePort`, `CodeServerPort` and the wrapper's rule pins the refused set, so a part that gains a listening port fails the test until it is listed). Anything else is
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
already close then, `upstream.go:282`) and by a record change. Until the numbers exist, a port opened from the console carries the warning "a page that loads many files at once may be refused".

## 4. Opening and closing

- **Where the record lives.** `<state_dir>/<id>/ports.json`, mode `0600`, owner the Bridge's uid, in the workspace's own directory (`0710`, one `--x` entry for the daemon, ADR-038 A1 W7-ACL: the daemon can
  search but not list or read it). Written **only by the Bridge process**, through one function, atomically (a temporary file in the same directory, `fsync`, `rename`). Strict closed shape, at most 4 KiB:
  `{"v":1,"ports":[{"port":3000,"opened":"<RFC3339>","by":"<login or mcp:client>","host_header":"original"|"localhost","public_until":null|"<RFC3339>"}]}`, at most 8 ports; any other key, a duplicate port
  or a port outside the rule of 3.2 makes the file **unreadable** and every port of that workspace closed (fail closed, logged once).
  The container cannot write it (no mount of `<state_dir>/<id>/` into the container: `work/`, `claude/` and the apps volume are what `BuildBody` mounts, `internal/workspace/docker/body.go:67`).
- **Who may write.** (1) The **console**, through a new write family on its **own socket** `console.ports_socket` (a `0700` directory, a `0600` socket, as `profiles_socket`): `POST
  /workspaces/{id}/ports` body `{"port":3000}` (open, private); `POST /workspaces/{id}/ports/{port}/close` body `{}`; `POST /workspaces/{id}/ports/{port}/public` body `{"minutes":30}` (only when the
  feature is on, 5); `POST /workspaces/{id}/ports/{port}/private` body `{}`; `POST /workspaces/{id}/ports/{port}/host` body `{"host_header":"localhost"}`. Every check of the S5 amendment applies: Host,
  secret, identity pair, exact `Origin`, `X-Cirak-Console-Action: 1`, `Sec-Fetch-Site: same-origin`, no query, `application/json`, 1 KiB, the body re-encoded by the gate. **The same-user owner gate** of
  ADR-040 3.1 is asked on every change as for the secret forms: a harness server running as the Bridge's own uid could otherwise write the record itself, and the harness is exactly the thing a prompt
  injection steers. Audit line (ADR-033 shape): `event=port_open|port_close|port_public|port_private|port_host`, the operator, the workspace id, the port (not a secret), the outcome and, for a public
  change, the end time; never a path, a header or a body. `WriteTemplates` grows by five (ADR-031 section 13). The workspace must exist and be **running** for an open; a close works on a stopped one.
  (2) The **MCP tool** `workspace_port_open` (DQ-P2), `workspace_port_close` and `workspace_ports` (list): **private only**; no tool has a public form, so **Chat can never make one public**; each call is
  audited with `by=mcp:<client>`; the same 8-port cap; the tool returns the **address** (`https://3000--<label>.<ws domain>/`) and the word "private: needs the console login".
  (3) Nothing else: not the harness, not the container, not a config file.
- **Opening is not publishing.** An opened port is reachable only by the signed cookie (2.2). A port that nothing listens on gives the card's "nothing answers on this port" (the relay's one fixed line,
  `relay.go:48`), which is also the **first signal** that an application is not running or listens on another address.
- **Stop, start, delete.** *Stop:* every forwarder socket of the workspace is closed before the container stops (as the OpenCode and code forwarders are, `upstream.go:282`), relay connections end, the **record
  stays**, and a **public** port reverts to private (its `public_until` is cleared). *Start:* the sockets of the recorded ports are opened again; nothing is dialled until a request comes. *Delete:* the
  directory goes with the record and the sockets; the name is dead for good (section 1). *Expiry:* a Bridge timer clears `public_until` and closes the public socket at the end time, and the gate also
  reads `public_until` on every request (cached for one second), so a missed timer cannot extend a public port.
- **Suggestions, as suggestions only.** The card lists, beside the opened ports, ports the Bridge **proposes**; nothing opens without the `POST`. (a) `forwardPorts` of the repository's
  `.devcontainer/devcontainer.json` or `.devcontainer.json` under the workspace's `work/`, read by the Bridge with a no-follow, bounded (64 KiB) reader of exactly those two paths, a tolerant
  JSON-with-comments parse that keeps only integers (and the port part of `"host:port"` strings), at most 16, each through the rule of 3.2; a file that does not parse gives no suggestion
  (UNVERIFIED that every real file parses: probe P5). Untrusted content (the repository may be hostile) never reaches a command or a name; only a number. (b) **Ports seen listening:** a new wrapper subcommand
  `cirak-ws-run listening` (no argument; reads `/proc/net/tcp` and `/proc/net/tcp6` of its own container; prints decimal ports in LISTEN state, 1024 and over, not 4096 or 8080, one per line, at most 32),
  run through the same exec seam on the card's **Scan** button and at most once every 10 seconds per workspace, so a page view costs no exec.

## 5. Public

**Off as a feature until `console.ports_public` is set** (default unset): with it unset the `/public` template answers `404`, the gate does not parse a `pub-` name (`404`), and no public socket is ever made.

- **What it is.** One port of one workspace, reachable **without a login** at `pub-<port>--<label>.<ws domain>`, until an **end time**. The name differs from the private one on purpose: the private link
  pasted into a chat does not become public, and a reader of a URL can tell. **DQ-P3:** the recommended cap is **one public port in the whole Bridge** (the maintainer's "one port can be made public").
- **End time.** Required: `minutes` from 1 to `console.ports_public_max_minutes` (default 60; the configuration refuses a value above 1440). A new `/public` while one is active **replaces** it (not
  extends past the maximum from now). The end is enforced twice (4); at the end, and on stop or delete, the host answers `404`.
- **A visible mark.** The console card shows a red **PUBLIC until <time>** badge on that port and the Bridge's journal has a line when it opens and closes; the response carries
  `X-Cirak-Public: until=<RFC3339>` (for a script); and the name itself says `pub-`. An application's page cannot be marked from outside without rewriting it, which the gate does not do.
- **What it passes.** **No login header, no cookie in either direction:** the request's `Cookie`, `Authorization` and everything of 2.4 are dropped, `Set-Cookie`, `Service-Worker-Allowed`,
  `Clear-Site-Data`, `Strict-Transport-Security`, `Alt-Svc` and the rest of 2.4 are dropped from the answer; `X-Robots-Tag: noindex` is added. Methods `GET`, `HEAD`, `POST`, `PUT`, `PATCH`, `DELETE`,
  `OPTIONS`; **no WebSocket upgrade**; request body at most **1 MiB**; response at most **16 MiB** (the stream is cut and the count noted); a connection lives at most 60 seconds.
- **Rate.** Per client address (the right-most `X-Forwarded-For` value, which only Traefik, the gate's single trusted peer, appends) **20 requests per second, burst 40**; for the port **100 per second**;
  16 concurrent; beyond that `429` with `Retry-After`. A failure budget of ADR-031 does not apply (nothing authenticates).
- **What is logged** (one journal line per request): `event=ports_public`, workspace id, port, method, status class, response bytes, outcome. **Never** the path, the query, a header, the client address or
  a body (the client address is held in memory for the rate limit only). Refusals by rate are counted per minute, not listed.
- **The risk, stated.** A public port exposes the operator's application to the internet through the Bridge's host: its bugs, its secrets in responses, and the load. The gate limits rate and size and
  the end time limits duration; it does not make the application safe. Also: the public socket reaches the **same container loopback** as the private ones, so an application that proxies to
  other loopback services (another port) can expose them; the card says so next to the button.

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

1. **DNS.** A wildcard record `*.ws.<domain>` (A and AAAA, or a CNAME) to the host that runs Traefik. With DQ-P1 recommended, `<domain>` is the new domain.
2. **Certificate.** A wildcard certificate `*.ws.<domain>` needs the **DNS-01** challenge (an HTTP challenge cannot issue a wildcard; from memory of the ACME rules, UNVERIFIED for his provider). In
   Traefik: a `certificatesResolvers.<name>.acme.dnsChallenge.provider: <his DNS provider>` and `tls.domains: main: ws.<domain>, sans: *.ws.<domain>`.
   **The token, smallest scope:** one API token of his DNS provider that can edit **only the zone of the ws domain** and nothing else (for example Cloudflare's "Zone / DNS / Edit" restricted to that single
   zone, plus read of that zone; the provider's own name for it differs: UNVERIFIED which provider he uses). With DQ-P1 recommended, the token cannot touch `nevzatcirak.com` at all. He puts the token in a
   Swarm secret or the environment of Traefik himself; **nobody asks him for it in a chat, and no worker, script or file in this repository ever holds it**. An option that needs **no token on the host**:
   delegate the challenge with a `CNAME _acme-challenge.ws.<domain>` to a zone he controls (an ACME-DNS service or a small authoritative server): more moving parts, listed so he can prefer it.
3. **The login app's callback.** **None.** The ticket flow reuses the console's session (2.2), so the GitHub OAuth app's callback and the `oauth2-proxy` instance of the console host do not change. He
   must make sure that `console.ws_login_host` (a console host) is behind forward-auth as the other console hosts are.
4. **Traefik's access log:** leave the query string out of it (or the log off) for the `ws` router; a ticket is single use and expires in 30 seconds, but a log should not hold it.
5. **Cirak's configuration keys (new, all optional; unset means the feature is off and the gate is exactly as before):**
   `console.ws_domain` (`CIRAK_CONSOLE_WS_DOMAIN`, a lower-case DNS name, which must not equal or sit under a console host), `console.ws_login_host` (default the first console host; must be in
   `console.hosts`), `console.ws_key_file` (`CIRAK_CONSOLE_WS_KEY_FILE`, `0600`), `console.ports_socket` (`CIRAK_CONSOLE_PORTS_SOCKET`), `console.ports_public` (`CIRAK_CONSOLE_PORTS_PUBLIC`, `1`
   to allow public ports), `console.ports_public_max_minutes` (default 60, at most 1440), `console.ws_drop_cookies` (a list, used only when the ws domain is under the console's domain). Each is
   guarded like the other console keys. `cirak config check` refuses a ws domain without a key file, a ports socket without a ws domain, and a public key without both.
6. **Prepared Traefik text** (dynamic configuration; **UNVERIFIED** against his Traefik version: the router rule syntax of `HostRegexp` differs between v2 and v3, so he adapts it):

```
http:
  routers:
    cirak-ws:
      rule: "HostRegexp(`^(code|(pub-)?[0-9]{4,5})--[a-z2-7]{26}\\.ws\\.example\\.com$`)"   # v3 form; v2 uses {name:regexp}
      entryPoints: [websecure]
      tls: { certResolver: ws-dns, domains: [{ main: "ws.example.com", sans: ["*.ws.example.com"] }] }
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
| TP2 | A sibling's script makes the operator's browser act on another application | Fetch Metadata plus exact `Origin` on every write and upgrade (2.3); the one residual is shadowing a same-named application cookie (2.3, 2.5) |
| TP3 | Cookie tossing or inbound leakage through the parent domain | `Domain` removed from application cookies; separate registrable domain recommended (DQ-P1); the PSL as an option (2.5) |
| TP4 | An application reaches the console or another service of the maintainer | cross-site with a separate domain; otherwise the console's exact-`Origin` and custom-header gates (2.3) |
| TP5 | Ticket theft or replay; open redirect from `/ws-ticket` | 30 s, single use, host-bound, signed; the host is checked against the record, `next` is a path; the gate answers `/__cirak/` itself (2.2) |
| TP6 | A request reaches another workspace's port, or a Cirak port (4096, 8080) | host to id to record to per-port socket; exec into that container only; the record API and the wrapper refuse the Cirak ports (3.2) |
| TP7 | Unknown, closed, stopped or deleted names | `404` before any dial, never an oracle; names never reused (1, 3.1) |
| TP8 | A public port abused (load, malware, secrets in responses) | off by default, an end time with a maximum, one port, a distinct name, rate and size limits, no login passed, a red badge (5) |
| TP9 | A prompt-injected agent opens ports | the owner gate, the 8-port cap, private only for MCP, audit with `by=`, no public from Chat (4) |
| TP10 | The harness writes the record itself | the same-user gate on every write; the container has no mount of the record (4) |
| TP11 | Exec-per-request exhausts the daemon or hits the cap of 64 | a per-host cap of 16 with `503`, the measurement and rule of 3.4, keep-alive only by D96's decision |
| TP12 | The ticket or a path reaches a log | single-use ticket; Traefik's query left out of the access log (7); the gate's journal has templates only (5, ADR-031 section 3) |
| TP13 | The wildcard certificate or the DNS token is stolen | token scope limited to one zone, held by Traefik only, never in chat or the repository (7) |
| TP14 | An application's `Strict-Transport-Security` or `Report-To` affects siblings or reports out | dropped on the application's response (2.4) |
| TP15 | Stale cookie after sign-out | absolute 8 h, key rotation ends all, stated (2.2) |

### 8.2 Slices (one day each; **what runs in parallel**)

| Slice | What | After |
|---|---|---|
| **PT1** | `internal/wshost`: the host shape (section 1) as pure functions (parse, build, reject), the label from an id and back, the table of valid and hostile names; no I/O | none |
| **PT2** | `internal/wsauth`: ticket and cookie mint and verify (HMAC, expiry, host binding, the jti set), the key-file reader; no I/O but the file | none (**parallel with PT1**) |
| **PT3** | `internal/workspace/ports`: the record `ports.json` (strict decode and atomic write), the rules of 3.2 and 4, expiry | PT1 |
| **PT5** | wrapper: `relay` rule instead of the closed list, the `[::1]` fallback, and `listening`; the refused-set test | none (**parallel with PT1 to PT3**) |
| **PT4** | the ports socket and the five write templates, the owner gate, the audit; ADR-031 section 13 in code | PT3 |
| **PT6** | provider: one forwarder socket per recorded port, `relayUpstream(n)` from the record, stop/start/delete/expiry, the 8-port cap | PT3, PT5 |
| **PT7** | the gate's ports surface: host shape, secret, cookie, `/ws-ticket` and `/__cirak/login`, Fetch Metadata, headers and responses (2.4), the `503` cap, WebSocket and SSE | PT1, PT2, PT6 |
| **PT8** | the editor on its own host: drop `/w/<id>/`, `/proxy/` and `/absproxy/` refused, `BuildWorkspace` | PT7 (**parallel with PT9, PT10**) |
| **PT9** | the console card: ports list, open and close, the host-header switch, suggestions, the public control (hidden unless on) | PT4 |
| **PT10** | the MCP tools (private only) | PT3 (**parallel with PT4**) |
| **PT11** | public: the `pub-` surface, rate, size and time limits, the badge | PT7, PT9; **off by default** |
| **PT12** | the configuration keys, `cirak config check`, `docs/deploy/CONSOLE.md`, the runbook probes of 8.4 | after PT7 |

The order that gets the maintainer something to click soonest: **PT1, PT2, PT5 in parallel, then PT3, PT6, PT7, PT4, PT9** (private ports); VS Code (PT8) and public (PT11) after.

### 8.3 Tests (written RED first in each slice)

PT1: a table of every valid shape and about forty hostile names (upper case, a port with a leading zero, 1023, 65536, `xn--`, a doubled `--`, an id with `_`, a 25- and 27-character label, a trailing dot, a port and `code` together, the bare domain, a host of another domain). PT2: tamper each field, a ticket for another host, an expired one, a replay, a cookie used as a ticket, a ticket used as a cookie, a key of another file; the jti set bound. PT3: the strict decode (extra key, duplicate, 9 ports, 4096, 8080, 1023, a symlink, a wrong mode, a wrong owner), the atomic write, expiry. PT5: the rule table of the relay (every refused port, a leading zero, a sign), `[::1]` after `127.0.0.1` fails, `listening` against a `/proc/net/tcp` fixture, **the refused-set test**. PT6: a socket per recorded port and none otherwise; stop closes them and clears `public_until`; delete removes them; no byte of the stream names a port. PT7: the gate's full order (nothing asked before the gates, the cookie before the record), forged headers (identity pair, secret without a cookie, a cookie for another host, `Sec-Fetch-Site: same-site` writes), `/__cirak/` never forwarded, the `Set-Cookie` rewrite, `Host`, the hostile response header set, the `503` cap, a WebSocket and an event stream through the relay. PT8: `/proxy/` and `/absproxy/` refused. PT4/PT9/PT10: every check of the S5 amendment for the new templates; the owner gate; MCP has no public form. PT11: the limits, the end time, the stop and delete cases, the key off. Mutants: each gate and each rule above removed once must be killed by a named test.

### 8.4 Live probes (**none was run**; each is UNVERIFIED until it is)

P1 an application on `0.0.0.0`, one on `127.0.0.1` and one on the container's own address are reached or refused as 3.2 says (rootless daemon, internal network). P2 a Node server on `localhost` binds
`::1` only and the `[::1]` fallback reaches it. P3 a Vite HMR socket idle for 6 minutes reconnects. P4 Vite and webpack-dev-server answer `Invalid Host header` for the original host and work with the
`Host: localhost` switch. P5 real `devcontainer.json` files (with comments) parse as 4 says. P6 a `Domain` cookie with a `__Host-` name is refused by the browser used. P7 **a script on `A.<ws domain>`
`fetch`es `B.<ws domain>` with credentials and the gate refuses it on Fetch Metadata; the same from a console host under the shared and under a separate domain.** P8 the pinned code-server has `/proxy/` and
`/absproxy/` and the gate refuses them. P9 the wildcard certificate issues by DNS-01 with the token of 7. P10 Traefik's access log with the query left out. P11 W7 step 3's 200 execs against the rule of 3.4.
P12 a forged identity pair, a forged secret and a stolen cookie against a mis-built router (one without the secret middleware) are all refused.

## 9. DESIGN-QUESTIONs (the maintainer chooses; recommendation first)

- **DQ-P1: a separate registrable domain for the workspace hosts?** **Recommended: yes.** It costs a second domain (a yearly fee, a registrar login, a second DNS zone and certificate). It buys: no cookie of
  the console or of anything else on `nevzatcirak.com` reaches or is set from a workspace host; the console's `Lax` cookie is cross-site; the DNS token touches only that zone. The alternative, `ws.nevzatcirak.com`, is safe by the gates but leaves the three residuals of 2.3 and 2.4 (tossing and
  inbound leakage against his other services, same-site with the console, a drop-list that cannot be complete).
- **DQ-P2: may the MCP tool open a private port?** **Recommended: yes**, private only, capped at 8, audited, with the address returned. It is how "open port 3000" works from Chat; it needs the console
  login to use, and the worst it does is put a link to the agent's own application in front of the operator. If he would rather have every open go through the console button, the tool becomes list-only.
- **DQ-P3: how many public ports at once?** **Recommended: one in the whole Bridge** (his words), `console.ports_public` unset by default, maximum 60 minutes by default.
- **DQ-P4: keep-alive on the gate's hop to a port?** **Recommended: yes, after the measurement of 3.4**, with the stated numbers. This touches **D96** (keep-alive off until measured), so it is his to confirm.
- **DQ-P5: which `Host` does an application see?** **Recommended: the original host**, with a per-port switch to `localhost:<port>`.

## 10. Alternatives considered and refused (consolidated)

A path prefix per workspace (the shared origin D110 removes); a friendly name; one `oauth2-proxy` per host; a `Domain` cookie for the ws domain; a bearer in the URL; one `ports.sock` with the port in the
stream; a published port, even on loopback (ADR-038 7.4); an open-ended public port; Chat making a port public; the harness writing the record; trusting `/proxy/<port>/` of code-server; re-using the console's
identity headers on the ws hosts (a router without forward-auth would then be a bypass).

## 11. Limitations and UNVERIFIED

Nothing was run (section 8.4 lists what must be). Browser behaviour of `SameSite`, `__Host-` and Fetch Metadata is from memory of the specifications; Traefik's rule syntax and access-log fields are from
memory and differ by version; the relay's behaviour on a rootless daemon for ports other than 4096 and 8080 is inferred from A3's reading; the cost of one exec per request is unmeasured (D96 waits for W7
step 3); whether a personal domain is accepted into the Public Suffix List is not known. The code the slices describe does not exist. The 8-port cap, the 8-hour cookie, the 128 MiB, 16 MiB and 1 MiB
bounds and the 20 requests per second are **starting values** chosen here to be small, not measured ones.
