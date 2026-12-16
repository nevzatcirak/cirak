# ADR-029: zero-friction setup (install, init, run as a user service, reach Claude Chat)

Date: 2026-11-30. Status: **ACCEPTED (D39, 2026-11-30)**: the maintainer answered all five questions of section 9 **as
recommended** (A1 root admission by default; the opt-in Cloudflare quick tunnel, experimental, behind the consent text;
`start`, `stop` and `uninstall` may run `systemctl --user` and `launchctl` in user scope with fixed argv and never as root;
a read-only in-flight status field is allowed; OAuth is deferred to its own ADR). It follows **maintainer decision D38
(2026-11-30)**: *install must be simple and usable immediately*; the v0.1.0-rc.1 install on the live host needed five
attempts (issue #117, maintainer install feedback of 2026-11-30, items 1 to 5).

This ADR itself changes no code; the code arrives slice by slice (section 2.F). **S1 is implemented** (decision A, the
ADR-012 amendment included). Where this ADR amends an accepted ADR it does so only as listed here:

- **ADR-012** (the registry is derived exclusively from the immutable operator session ACL) for decision A, as the
  amendment that ADR-022 section 12 (D16 Q7, slice S9) already requires before any code widens admission (the amendment
  text is "Amendment A1" at the end of ADR-012);
- **ADR-027 section 2 item 5 and `cmd/cirak/initservice.go:15`** ("init never runs systemctl or launchctl and never
  starts anything") for decision E: the new `start`, `stop` and `uninstall` commands run `systemctl --user` or
  `launchctl` for the **user's own** service. `init` itself keeps its rule and never starts anything unless it is asked to
  by an explicit answer (decision E);
- the init interview of **ADR-027 section 2** (what is asked) for decisions A and B.

It keeps ADR-006, 010, 011, 014, 019, 020, 022, 024, 025 and 026 as they are, and it keeps every security invariant of
`AGENTS.md`: no implicit native permission approval, single writer, no replay of an uncertain mutation, no grant
restored from history, no secret in a config, argv, log or audit line, remote mode only over TLS with a bearer token whose
lifetime is at most 168 h. A feature of the target experience that cannot be made true without weakening one of them is
**not** made true: section 1 says which, and why.

Evidence labels. **V** = verified on 2026-11-30 from the cited source (this repository at `main` `55fd330`, read, not
run; the Anthropic and Cloudflare pages fetched on that date). **U** = **UNVERIFIED**: nothing was run against a live
Claude, a live tunnel or a live OpenCode in this research, so every runtime claim about them is U until the acceptance
evidence of section 8 exists. Sources are listed once, at the end (S1 to S9).

## 0. Measured starting point (measure first)

What a first setup asks and does today (V, `main` `55fd330`):

| Fact | Where |
|---|---|
| `cirak init` asks, in order: listen address, OpenCode URL, workspace root, **one native session ID**, (remote: TLS cert, key, public origin, principal), lifecycle root. Every other value is a flag or a default. | `cmd/cirak/init.go:428-470` |
| Zero session IDs is a usage error; the policy constructor also refuses an empty set. | `init.go:451`, `internal/security/policy.go:49` |
| The OpenCode URL default is `http://127.0.0.1:4096`, the listen default `127.0.0.1:8080`. | `init.go:60-61` |
| The probe is one bounded `GET /session/status`, with the credentials if there are any; an unreachable server is reported, not fatal; a 401 is reported by `doctor`, not by `init`. | `init.go:1163-1177` (probe), #117 item 1 |
| The service step writes a **system** systemd unit or drop-in (needs `--service-user`, root to install) or a launchd plist, and **never runs `systemctl` or `launchctl`**; it prints the commands. A systemd **user** unit does not exist. | `initservice.go:15,84-118,120-160` |
| `cirak` has no `start`, `stop`, `status`, `connect`, `token` or `uninstall` command: the subcommands are `version`, `config`, `doctor`, `init`, `admin` and the implicit serve. | `main.go:24-60` |
| The existing-tool check is a conjunction: the session ID is in the ACL **and** its live directory is under an allowed root. | `internal/security/policy.go:56-61,84-94,137-143`; `internal/mcp/server.go:113`; `internal/mcp/discovery.go:356` |
| The discovery tools (`list_sessions`, `find_sessions`, `list_repositories`, `get_repository`) iterate the **ACL IDs**, not a native listing, and revalidate each directory. | `discovery.go:295-365`; ADR-012 "Decision" |
| ADR-022 D16 Q7 chose O2 (wide grant for sessions under a lifecycle root) **behind a per-root operator flag `existing_tools`, default off**, and made the ADR-012 amendment (slice S9) a precondition. The flag is parsed and **grants nothing**. | ADR-022 section 12 item 7; `internal/lifecycle/config.go:99-102,232` |
| The Bridge MCP handler answers with JSON, not an event stream (`JSONResponse: true`). | `internal/mcp/server.go:363` |
| Remote mode requires TLS **at the Bridge** (`r.TLS == nil` is refused), the exact configured public Host, at most one Origin equal to the configured origin, and the exact path `/mcp`; forwarded headers are ignored. | `internal/security/remote.go:120` and the type comment; ADR-019 section 1 |
| The token is read once at startup; **rotation needs a restart**, and a restart loses in-memory executions, idempotency and parent records (ADR-010). | ADR-019 section 1; `docs/CONTRACTS.md:873` |
| The connector's request header **cannot be edited in place**: a changed token or URL means removing and adding the connector again. | `docs/QUICKSTART.md` section 8; `docs/H3_CONNECTOR_GUIDE.md` |

What Claude requires of a custom connector (V, official pages of 2026-11-30, S1 to S3): the server must be **reachable
from Anthropic's cloud over the public internet on the standard HTTPS port 443** (a URL with another port is not
connected); authentication is OAuth, **or fixed credentials sent as request headers** (an API key or bearer token), or
no sign-in; Claude connects from Anthropic's infrastructure for every client, never from the user's device; **MCP tunnels
(research preview) are for the Claude API and Managed Agents and are not available as connectors in claude.ai** (S3). The
support page states no transport. This repository's H3 guide (2026-10-24) recorded request headers as a limited
organisation beta; the 2026-11-30 page lists them without that qualifier. Whether the user's own plan offers them stays a
per-account check (U).

## 1. What the target experience can and cannot make true

| Target line (D38) | Verdict |
|---|---|
| 1. install puts `cirak` on PATH | **True today**; no change. |
| 2. `init` asks at most one question in the common case | **True after slices S1 and S2** (decisions A and B). The one question is the workspace-root confirmation; with Enter it is the current directory. It is not zero because the root is a trust statement (A). |
| 3. `cirak start` runs a user service, no second terminal, no `--config` | **True on Linux with systemd user sessions and on macOS**; **U** on a host without a user manager (WSL2 without systemd, containers): there `cirak start` runs the Bridge in the foreground and says why (decision E). |
| 4. `cirak connect` prints what Chat needs **and** gets a reachable HTTPS URL with the least work | **Partly true**: the URL is reachable in one command only through a third-party tunnel (decision C), which has a cost the user must accept (decision C). The **connector itself cannot be made zero-friction**: its header is not editable (so every token rotation and every URL change is a remove-and-add in claude.ai), and the token lifetime is capped at 168 h (ADR-019). This ADR does not claim otherwise; OAuth would remove both and needs its own ADR (ADR-019 option 3). |
| 5. `doctor` stays the single troubleshooting entry point | **True**; every new command ends with the `doctor` line it would show, and no new command diagnoses on its own. |

## 2. Decisions and the invariants they keep

Each of A to F recommends one option, lists the alternatives and states what stays unchanged.

### A. The session allowlist becomes optional

**Today** the allowlist is a conjunction with the root ACL (section 0). A session is usable only if the operator listed its
ID **and** its live directory lies under a root. `init` therefore has to ask for an ID that exists only in OpenCode, which
is the largest source of friction (the maintainer typed one by hand, #117).

**What the per-session ID protects beyond the root ACL** (analysis; each row is what is lost if only the root remains):

| Protected property | Does the root ACL alone cover it? |
|---|---|
| **Which conversations Chat may read.** `read_session_history` returns a whole conversation, tool output included. The ID list is per-conversation confidentiality; the root is per-directory. Two sessions in one tree (an old one that handled a secret, a current one) are one decision under a root. | **No.** Residual: every session whose live directory is under the root becomes readable and listable (titles, parent links, state) by Chat. |
| **Which sessions Chat may drive.** `send_prompt` and `interrupt_execution` act on an admitted session. A session in which the operator already granted native permissions ("always allow") is driven with those permissions; Cirak never approves anything (invariant), but it does not remove an existing native grant either. | **No.** Residual: an admitted session carries the native permission state it already has. The native harness stays the gate; Cirak adds no authority. |
| **Who can add a session to the usable set.** Today only the operator, by editing the ACL. Under root admission anyone who can make OpenCode create or open a session under the root (a local process holding the OpenCode credential; an agent that spawns a child session; ADR-022 F-2: the directory of a session is decided by request routing) extends what Chat can use. | **No**, unless the OpenCode instance is the operator's own: then the same principal could already do all of it. Residual: shared OpenCode instances and agents that spawn sessions. Mitigation in A below: the OpenCode server must be owned by the invoking user (B), and `acl.sessions` stays available as a tightening. |
| **Sessions of other users on a shared OpenCode.** | **Mostly**: a session's directory is a path; another user's session lives under that user's tree, outside the operator's root. **Not** when two users share one tree (a group-writable root). Residual stated, not solved. |
| **A session whose directory moved.** | **Yes.** `directoryAllowed` resolves the live directory per call and requires it to be its own canonical path under a root whose identity (device, inode) is the one at startup; this is independent of the ID list. |
| **Parent and child sessions** (a native sub-agent session). | **Yes, and better**: a child under the root is independently authorized by its directory (ADR-012: a parent is exposed only after independent authorization). Today a child is unusable until its ID is listed. |
| **Enumeration cost.** Discovery today iterates ACL IDs (at most 1000, a 10 s deadline). A root-implied set has to be **listed from OpenCode** and filtered per candidate. | **New work**: ADR-012 already says H4-B "must introduce distinct explicit metadata-discovery grants before using a repository-wide native list". A is that decision. |

**Options.**

- **A1. Admission by root, `acl.sessions` an optional tightening (recommended; accepted, D39).** If `acl.sessions` is
  **absent**, a session is admitted when its live directory resolves to its own canonical path under an allowed root
  whose identity (device, inode) is still the one at startup: the existing `directoryAllowed` check in
  `internal/security/policy.go` (it is a canonical-path and root-identity check; **`os.OpenRoot` is not part of it**: it
  confines the reads of `OpenStorage`, which the same session gate guards). If it is **present and non-empty**, behaviour
  is exactly today's conjunction. **Present and empty is refused by `config check`** (an emptied list must never widen
  access by accident). Admission is decided **per call from live native data**; nothing is stored, restored or cached
  beyond one in-flight check (the existing bounded `allowChecks` group), so "no grant restored from history" holds. A new
  closed audit field `admitted_by: "root" | "acl"` records which rule admitted each request; no path is logged. The
  discovery tools list the native sessions under the roots with the existing bounds (ADR-012: 1000 entries, 10 s,
  per-candidate revalidation), and fail explicitly past the bound rather than listing a partial set. The live **H6 host
  keeps its explicit list**: its config has `acl.sessions`, so nothing changes and no migration is forced.

  **The gates A1 changes** (review #643 P3-1: the session gate is not only in the workspace check; `Policy.Sessions` was
  read in each of these, and root admission replaces each read by one admission question, `Policy.Admits(id)`, which is
  list membership or, in root mode, a valid non-Claude ID, always followed by the unchanged per-call directory check):
  `security.Policy.Allows`, `AllowsContext` and `OpenStorage` (so a root-admitted session also opens its repository
  metadata through the confined reader, and an unadmitted one does not); `mcp.Server.authorized` (which gates
  `get_session`, `read_session_history`, `send_prompt`, the execution tools, `reply_permission` and the archive tools, and
  runs **before** `AllowsContext`); the discovery source, which becomes the bounded native listing in root mode; and the
  dashboard source's own session gate. Claude Code sessions are admitted by the operator list, or in
  `harness.claude.mode: single_user` also by root under ADR-021 A1 section 3; `config check` refuses an enabled adapter
  without `acl.sessions` only in `two_user` mode. `Policy.Admits(id)` gains a third rule for `claudecode:` IDs accordingly;
  the single-writer lock of a root-admitted Claude session is taken at its first `send_prompt`, as under A1 for OpenCode.

  **Writer ownership under A1** (found while implementing S1; the ADR text above assumed the ACL IDs exist at start).
  The single-writer locks of ADR-010 are taken at start for **every listed session**; with no list there is nothing to
  lock at start. A root-admission writer therefore takes the lock of a session at that session's **first `send_prompt`**,
  before any native call, in the same directory, with the same file name and flock, and keeps it until it exits. A session
  another writer owns refuses the mutation (`FORBIDDEN`); reads and a read-only Bridge take no lock; and the two modes
  exclude each other per session in both orders. Without this a root-admission writer would bypass the per-session
  exclusion that the invariant "single writer" is built on.
  Safeguards that ship with A1 (each is a slice acceptance test, decision F): `init` shows the **count** of sessions
  currently under the chosen root in its summary (titles are not shown), so the operator sees what Chat will be able to
  use before pressing Enter; `doctor` prints the same count and `admitted_by` mode; the workspace root may not be `/` or
  the home directory itself without an explicit confirmation (B); a single global `--read-only` and `limits` stay as they
  are.
- **A2. Root admission for read tools only; `send_prompt` and `interrupt_execution` still need a listed session.** Smaller
  blast radius, but then a fresh user cannot continue a session without editing the ACL, which is the friction D38 is
  about. Kept as the fallback if the maintainer will not accept A1's residual risk (question 1).
- **A3. A per-root flag (ADR-022's `existing_tools`).** Already specified for lifecycle roots only; it does not help the
  common first setup, because a lifecycle root is where Chat *creates* sessions. A1 supersedes it for the existing-tool
  check; the flag stays parsed and inert as today, and the lifecycle semantics (create caps, modes) are unchanged.
- **A4. Keep the list, make init discover IDs from OpenCode and ask to confirm.** Zero security change, one list prompt
  left (and a stale list after every new session). Rejected as the default, kept as the way `init --restrict-sessions`
  builds a tightened list.

**Residual risk of A1, stated.** (1) Every session under the root is readable and drivable by Chat, including sessions
the operator forgot about and sessions with pre-granted native permissions. (2) On a shared OpenCode or a shared tree,
other principals can enlarge the set. (3) A prompt-injected agent that creates a child session under the root enlarges it
for Chat (it already runs as the operator). The compensating controls are: the root is the operator's own explicit
answer, the OpenCode server must be the invoking user's own (B), `acl.sessions` remains available, the native harness
keeps every permission gate, and the audit shows `admitted_by`. This is a **security-critical change** (AGENTS.md): it
needs independent review and the negative tests of slice S1.

### B. Detection over questions

| Setting | Detection (in this order) | Never |
|---|---|---|
| OpenCode URL | `--opencode-url`; else `OPENCODE_URL` (the config key `harness.opencode.url`) as the config reads it today; else probe loopback candidates `4096` then `4097` to `4110` **and** the invoking user's own loopback listeners on **any** port (rc.2 R2-3: Linux `/proc/net/tcp` and `tcp6` LISTEN sockets on a loopback address whose uid column is the caller's; macOS `lsof -n -P -l -a -iTCP -sTCP:LISTEN -u <uid>` with a fixed argument list and no shell (`-a` ANDs the selectors, `-l` prints the numeric uid, and the parser keeps only rows of the caller's uid: without `-a` lsof prints the union and other users' listeners would be listed, R676-FIX-4 / #687 F1); at most 24 of them are probed, 3 s each; the enumeration is the provenance (a `/proc` row of the caller's uid, or `lsof -u <euid>`), and the owner is read again right before the probe wherever it CAN be read: a known different owner, or nobody listening, skips the port, while an owner that cannot be read (macOS) is taken from the enumeration, read again before any credential; the address family travels with the port, so a `::1`-only listener is probed on `::1`, and where the owner cannot be read (macOS) the enumeration confirms a chosen server only when the URL's address is exactly the listed address (`127.0.0.1` or `::1`; `localhost`, a wildcard or another address matches nothing, so a typed URL on the same port at the other address gets no credential, #686 P2-1); a wildcard or LAN bind is not a loopback listener) with **no credentials** (the existing `GET /session/status`); the interview prompt **never defaults to a server another user owns** (with none of the caller's own found it has no default and says so, and the summary says why); a process hint (an `opencode` command line **owned by the invoking uid**) only ranks the candidates. **The owner lookup of a given port is Linux-specific** (review #643 P3-3): it reads `/proc/net/tcp` and `tcp6`; `doctor --from-unit` reads `systemctl show` MainPID for a **known** PID on a **configured** port. **The enumeration of the caller's own listeners has a macOS form** (`lsof -u <euid>`, above). A port found only by the range scan on a host with no owner lookup (macOS, WSL2 without `/proc`) has an owner that cannot be determined (**U**), and that is **fail-closed**: no auto-selection, the interview asks for an explicit `--opencode-url`. The "answered as OpenCode" test must not accept any `200` JSON (the status decoder takes any `map[string]Status`): it requires the shape of a real `/session/status` answer. | Never send credentials to a port before it has answered as OpenCode **and** its socket owner is the invoking uid (a loopback port may be any local process: sending Basic credentials to it is a leak). Never select a server whose owner is another user (the root OpenCode on `:4096` rule): the interview says "found one owned by <user>; pass `--opencode-url` to use it deliberately" and continues. **An explicit `--opencode-url` (or `OPENCODE_URL`) selects the server; it does not waive the credential rule** (R649-FIX-1, review #653 P2-1): a credential is sent only to a listener whose owner is the invoking uid, an explicit URL included, and the owner is read again right before each credential-bearing probe; a server of another user, or one whose owner cannot be determined, may be used only when it asks for no credential, otherwise the setup stops and says to configure the credential manually. The owner read and the credential request are **not atomic**: a listener that changes hands in that window can still receive the credential (R649-FIX-2, review #657 P3-1). **S2 implements "no auto-selection" as follows:** only a candidate whose listener is owned by the invoking uid is selected automatically; an unverified one is reported, the interview asks for its URL typed in full (Enter does not select it), and `--yes` stops. **The OpenCode signature** is the pair of answers, an object from `GET /session/status` whose keys are session IDs with a `type`, and an array of sessions from `GET /session` (an idle server answers `{}` to the first, so the status body alone cannot be the test). A scheme-less `127.0.0.1:4097` is accepted as `http://127.0.0.1:4097` (#117 item 2) and a failure re-asks, it never aborts the interview. |
| OpenCode credentials | If the unauthenticated probe says 401: `OPENCODE_SERVER_USERNAME` + `OPENCODE_SERVER_PASSWORD_FILE` (the file is read by the existing `readSecret`); else the `LoadCredential=` source of a **named** unit (`--from-unit`, the #600/#601 discovery, as the unit's user); else ask once with the answer hidden, **validate it against the server inline** and re-ask on a 401. | Never write a config that `doctor` would REFUSE: a rejected credential is an error at the prompt (and in `--yes` mode a non-zero exit), not a `result: clean` (#117 item 1). The password is never in argv, the config or a log. |
| Workspace root | The current directory. | **A root that does not exist (operator mode, rc.2 R2-4):** if its parent exists and the caller can write it, the interview asks `[Y/n]` and creates exactly that one directory (mode `0700`, no `chown`, no ACL, never more than one level, never through a symlink); otherwise it prints `sudo install -d -o <user> -g <group> -m 0700 <dir>` and **asks again** instead of aborting. The service-account advice (`chown root:<group>` and `setfacl`) is printed only when a service user is named. `/` and the home directory itself are refused unless confirmed with a typed `yes`; a root that is not a directory, not canonical or not readable by the service user is refused as today. |
| Listen address | First free loopback port from `8080` (bind-test, then release); `--listen` overrides. | A non-loopback listen in local mode (unchanged). |
| Token, expiry | Generated, `0600`, expiry `now+168h` as today. | Not printed by default (D). |
| Lifecycle root | None (off), as today; asked only with `--lifecycle-root` or `--advanced`. | Not asked in the common path. |
| Mode | Local, unless `connect` switches it to remote (C). | Remote settings are never inferred from a certificate alone (ADR-027). |

The summary is one screen: OpenCode URL and owner, credential source (a name, never a value), root and the session count
(A), listen address, config path, token path and expiry, service kind. **Enter accepts, anything else edits one line.**
`--yes` keeps its meaning (no prompt, every answer a flag) and fails closed where a detection is ambiguous (two
candidates, a foreign owner, a credential that does not validate).

Alternatives considered: probing a wider port range or `ss`/`lsof` output (more false positives and a new external
dependency; rejected), reading OpenCode's own config or auth files for the URL and credentials (forbidden: provider and
harness config files may hold keys, and the project rule is never to read them), asking every question as today
(the status quo).

### C. Reaching Claude Chat

Claude Chat cannot reach `127.0.0.1` (S1: Anthropic's cloud, public internet, port 443). The three options:

| Option | What the user does | What it costs | Notes |
|---|---|---|---|
| **(i) `--remote` with own TLS and a public host (today)** | own DNS name, a publicly trusted certificate, the Bridge or a proxy on **443**, firewall rules | highest effort; stable URL | The Bridge listener today is on a configurable port; Claude connects only to 443 (S1), so a proxy or a privileged bind is needed. Fully under the operator's control. |
| **(ii-a) tunnel helper, quick tunnel** (`cirak connect --tunnel cloudflared`) | have `cloudflared`; answer one consent question | no account, no domain, one command; **the URL changes every time the tunnel starts** (S4), so every restart of the tunnel is a connector remove-and-add; no uptime guarantee (S4); quick tunnels are for development and testing (S4) | **A third party terminates TLS and sees every MCP request and response** (prompts, file contents, session history). That is a trust-boundary change the user must consent to explicitly, in the command's own words, once per tunnel. |
| **(ii-b) tunnel helper, named tunnel** | a Cloudflare account and a zone, an interactive `cloudflared tunnel login` | stable hostname, so the connector survives restarts; more one-time steps; same third-party TLS termination | Not automated in v0.1.x (needs the user's account); `connect` prints the exact documented steps and validates the result. |
| **(iii) documented manual tunnel or proxy only** | follow the guide | none of ours | Zero code, zero new trust surface, highest friction. |

What the Bridge needs from any of them (V, code): the Bridge must run in **remote mode** (TLS at the Bridge, the exact
public Host, the exact Origin, `/mcp`, a named principal, a token with an expiry), so a tunnel is **not** a plain
`--url http://127.0.0.1:8080` pass-through: the tunnel hop to the Bridge must be TLS with a verifiable certificate, and the
Host seen by the Bridge must be the public one. A quick-tunnel host is known only **after** the tunnel starts, while the
Bridge needs it at startup, so the order is: start the tunnel, read its hostname, write the config, start the Bridge.
`connect` therefore (1) generates a self-signed certificate for the **origin hop** only, owned by the user and valid for
loopback, and points the tunnel's origin CA pool at it (no `--no-tls-verify`, no plaintext hop; **U**: that cloudflared
passes the original Host unchanged and accepts the pool, to be measured in slice S4), and (2) parses the hostname from
cloudflared's output as **untrusted data**: it must match `^https://[a-z0-9-]+\.trycloudflare\.com$` exactly and is
otherwise discarded. Cloudflare documents that its quick-tunnel edge buffers server-sent events (S4); the Bridge answers
with JSON, not an event stream (`server.go:363`), so the request path is expected to work, but whether Claude opens a
standalone event stream that a buffering edge would break is **U** and is a slice S4 acceptance check on the real network.
Cloudflare's optional email one-time-PIN gate for quick tunnels needs an interactive browser and does not support
non-interactive clients (S4): it cannot protect a Claude connector and is not used; the **bearer token is the only gate**,
exactly as in remote mode today, and the public URL answers 401 to anyone without it.

Security bar (all options): never expose an unauthenticated MCP endpoint (the listener keeps refusing to start without
the token); token lifetime at most 168 h; `connect` refuses a plaintext origin hop; a tunnel URL that changes is reported
as a **re-entry cost** at the moment it happens, not hidden.

**Recommended default for v0.1.x: (ii-a) as an opt-in trial path, with (ii-b) as the documented way to keep it.**
`cirak connect` without `--tunnel` never starts a tunnel: it prints what Chat needs for a URL the user already has (option
(i) or (iii)). `cirak connect --tunnel cloudflared` asks the consent question (third-party TLS termination, changing
URL, no uptime guarantee), then does the sequence above. The reason is D38: it is the only path that gives a working
connector in minutes without an account or a domain, and its two costs (URL churn, third-party TLS) are the ones the
user can be told in one screen. If the maintainer will not accept a third party in the default path, the fallback is (iii)
with the printed values and `doctor` hints only (question 2).

### D. Token handling

Never print the token by default. `cirak connect` shows the connector values it can show safely and says where the token
is: `Authorization: Bearer <the contents of /path/to/token>`. The token is printed **only** on explicit request:
`cirak connect --show-token` on a terminal (refused when stdout is not a terminal), at most once per run, with the
shell-history warning; on a terminal without the flag `connect` asks `Show the token now so you can paste it into
Claude? [y/N]` (default no); `--yes` never prints. A token is never in the config, argv, a log, an audit line or a
dashboard (unchanged).

`cirak token rotate` writes a fresh token to a **new** `0600` file next to the old one (an existing file is referenced,
not regenerated: the ADR-027 rule), points the config at it with the 168 h deadline (task #1203, D72 item 4: `--valid-for <Go duration>` sets another one, at least 1 minute and at most `limits.token_max_lifetime`, itself at most 720 h; above the limit the command refuses and names the key; `cirak doctor` warns from 5 days before the deadline), then **tells the user what rotation
costs**: it takes effect at the next Bridge restart (ADR-019) and the connector must be removed and added again. It does
not restart the Bridge itself unless the user answers yes, and it goes through the restart guard of decision E. The old
token stays valid until that restart (ADR-019: stopping the service revokes it at once).

### E. Command surface

| Command | Does | Writes | Never |
|---|---|---|---|
| `cirak init` | the interview and summary of B; writes the config, the token file (if new), the overlay and lock directories, and, with `--service` or after a yes, the **user** service file; optionally offers `start` at the end | config `0600`, token `0600`, service file | starts anything without a yes; runs `systemctl`/`launchctl` itself (it calls `start`, which does) |
| `cirak start` | installs-if-missing and starts the **user** service (`systemd --user` on Linux, a LaunchAgent on macOS); with no user manager runs the Bridge in the foreground and says so | the unit or plist, once | needs no `--config`: the default config path is used (ADR-027 section 1.2) |
| `cirak stop` | stops it (revokes the token at once) | none | stops while an execution is in flight without `--force` (below) |
| `cirak status` | one screen: running or not, config path, listen, mode, token expiry, session count (A), `doctor` summary line | none | prints a secret |
| `cirak connect` | C and D | the origin certificate and, with a tunnel, the remote settings in the config | prints the token without D's consent |
| `cirak doctor` | unchanged: the single diagnosis entry point | none | |
| `cirak token rotate` | D | new token file, config pointer | restarts without the guard |
| `cirak uninstall` | stops the user service and removes **only what Cirak wrote** (service file, and with `--purge` the config, token, overlay and lock directories, each listed first and removed after a typed `yes`) | none | removes anything it did not write, the binary (the package or `install.sh` owns it), or OpenCode |

**The restart guard.** `stop`, `token rotate` and any `connect` that changes the public origin end in a Bridge restart,
which loses every in-memory execution, idempotency and parent record (ADR-010). They must therefore (1) ask the running
Bridge whether an execution is in flight (a read-only call over the admin socket or the dashboard's status source;
**U**: neither exposes an in-flight count today, so slice S3 adds a read-only `status` field and its negative tests) and
refuse unless `--force` is given when one is, (2) refuse when the answer cannot be obtained, and (3) never reuse an
idempotency key across the restart (the key space is the writer's, not the command's). A command that cannot meet this
says so instead of restarting.

**Amending ADR-027's "never runs systemctl".** That rule was a safety choice for a wizard that might run as root on a
shared host. `start`/`stop`/`uninstall` run only `systemctl --user` or the user's own `launchctl` with fixed arguments (no
shell, no user-supplied unit name) and print each command before running it. (**Amended by D40, below:** root is no
longer refused; it is a user with its own scope.) `init` keeps the rule.

**Amendment D40 (maintainer decision, 2026-12-01): Cirak is per user, root included.** The maintainer's words: "root ile
yaptıysak onunla da çalışsın, başka bir kullanıcı ile yaptığımızda onda ayrı ilerlesin." Whoever runs `cirak init`,
`start`, `status`, `stop`, `connect`, `token rotate` or `uninstall` gets an independent setup in their own scope (config
`~/.config/cirak`, state `~/.local/state/cirak`, their own port, token, locks, overlay and service). This amends sections B
and E, and supersedes the earlier "refuse root" rule of this section:

1. **No root refusals.** `start`, `stop`, `status`, `uninstall`, `connect` and `token rotate` work as root. Each prints one
   line on standard error: `running as root: this Bridge is root's own; prefer a normal user for daily use`. `doctor`
   names the user and the scope on its first line.
2. **Scope and unit names, per user.** A normal user: the user manager (`systemd --user`, unit `cirak.service` in their own
   manager; a LaunchAgent in their own domain), else the foreground; a normal user never writes a system file. **root:**
   root's own user manager when it has one; otherwise a **system unit** `cirak-root.service` (`User=root`, the `Written by
   "cirak start"` marker, `Restart=no`, written under the system unit directory) driven by the same fixed-argv runner
   (`systemctl daemon-reload`, `enable --now cirak-root.service`, `is-active`, `stop`, `disable --now`; no `--user`, no
   shell); on macOS root's own **LaunchDaemon** `com.nevzatcirak.cirak.root` (`UserName` root, `KeepAlive` off, bootstrapped
   into the `system` domain). A system fallback for a non-root user is named `cirak-<user>.service` (a user name that is
   not letters, digits and `. _ -` is refused, never escaped), so two users never share a unit name; no command ever names a
   unit of an operator-supplied name. Once root has its own system unit (and no user unit), later commands stay in that
   scope even in a login that offers a user manager.
3. **Detection (replaces R2-1).** For every user, root included, auto-detection selects only a server whose listener is
   owned by the **caller's uid**; root therefore finds root's own OpenCode. A server of another uid is reported and never
   auto-selected. The summary always shows the chosen URL and how its owner was found; **for root it adds an `owner: root`
   row** (a normal user's golden screen is unchanged).
4. **Explicit wins (replaces R2-2).** An explicit URL (`--opencode-url`, or `OPENCODE_URL`) **and** an explicit credential
   source (`--opencode-password-file`, or `OPENCODE_SERVER_PASSWORD_FILE` with `OPENCODE_SERVER_USERNAME`) are used even
   when the listener is owned by another uid, or its owner cannot be verified, after a one-line notice (`you chose both
   the URL and the credential source`). A **typed** password for such a server needs `--opencode-url` **and** a `y/N`
   confirmation (default no). A server found by detection, or a URL typed at the interview question **or at the
   summary's `opencode` edit**, never receives a credential (the flag/environment URL and the typed URL are kept apart; an
   edit starts from nothing approved). The approval of a **file** credential does not cover a **typed** password: after a
   rejected file the typed password asks its own `y/N`. A listener that changes hands after it was chosen, or after the
   approval, receives nothing: the owner is read again right before every credential-bearing probe and compared by
   **class and owning uid** (a different foreign uid is a change of hands; an unreadable uid compares equal only to
   itself).
5. **Isolation.** Ports are searched per user from 8080 skipping busy ones; locks, token, overlay and audit sit under the
   user's own directories; `status` looks only at the caller's own unit or agent; `doctor` names the user and scope.
6. **Existing deployments are unchanged.** The live H6 system unit (`harness-bridge-private.service`, explicit
   config/environment) and any unit `cirak init --install-service` wrote (`cirak.service` under the system unit
   directory) keep working byte for byte; the per-user commands never touch a service file that does not carry their
   marker, and never one of another name: `stop`, `status`, the restart guard of `connect` and the restart of `token
   rotate` issue no command about a service whose file is absent or does not carry the marker **in its header** (the first
   lines the renderers write; a marker anywhere else in somebody else's unit does not count). This is a trust change for **root and credential sending**: it needs the
   independent review that S1 and S4 needed.

**R2-9 (rc.2, a config that changed under a running service).** `cirak start` over a service that is already running is
an idempotent `enable --now`: it never restarts the process, so after `init --force` the OLD config kept running while
`status` printed the new one. Decision: **`start` refuses, `restart` applies** (the refuse-and-name-the-command choice,
not an automatic restart, because a restart loses every in-memory execution, idempotency and parent record, ADR-010).
cirak records, in the user's own state directory (`<state>/cirak/start-record`, mode 0600), the config path and the
SHA-256 of the file that its last `start`/`restart` applied. (1) `start` on a running service **that cirak wrote** (the
header marker, `notOurs`) whose file changed since that record fails with one line naming `cirak restart`; an unknown
record (a start by `systemctl`, an older start, another config file) keeps the old idempotent behaviour and is never
claimed as up to date. (2) `status` of a running service prints `applied: yes | no (...; run cirak restart) | unknown` and
`listening: yes | no (nothing answers on <address>)` (one TCP dial of the configured listen address, loopback for a
wildcard), so it cannot say `running: yes` while `doctor` says nothing listens there. (3) `cirak restart` (per-user user
manager, root's own system unit, LaunchAgent and LaunchDaemon): stop through the restart guard (refused while an execution
is in flight or the answer is unknown; `--force` overrides) then start, which rewrites the record; a service that is not
running is just started; a service file cirak did not write is never touched; no config gives the one-line `no config`
refusal. (4) `init` that replaces an existing config prints the next step, `cirak restart`; it never restarts by itself.

**Platform notes.** *Linux:* `systemd --user` needs a user manager and, for the service to run after logout,
`loginctl enable-linger` (a system-level setting `cirak` will print as a hint, never run). *macOS:* the LaunchAgent that
`init --install-service` already renders (`initservice.go:120-160`); `start` loads it with `launchctl bootstrap
gui/<uid>`. *Windows (WSL2):* a WSL2 distribution often lacks systemd; `start` detects that and runs in the foreground
(ADR-026 section 1.2; native Windows is ADR-028). The tunnel binary and the `trycloudflare` path work inside WSL2 (**U**).

### F. Slices

At most five, each reviewable alone, each with its acceptance tests. No test touches a real network, a real OpenCode or a
real tunnel; real-tunnel and real-Claude evidence is a separate acceptance step (section 8).

| Slice | Content | Acceptance tests (RED first) | Mutants it must kill |
|---|---|---|---|
| **S1** Optional allowlist (A1) + ADR-012 amendment (**implemented**, D39) | `acl.sessions` optional; present-empty refused; per-call root admission; discovery by bounded native listing; `admitted_by` audit field; lazy per-session writer locks; docs: the ADR-012 amendment text | with sessions absent: a session under the root is admitted, one outside is refused, a session whose live directory moved out is refused, a symlinked directory is refused, a replaced root is refused; with a list: today's conjunction exactly; empty list refused by `config check`; discovery past the 1000 bound fails explicitly; the audit line carries `admitted_by` and no path; the H6 explicit-list config behaves as before; a second writer on one lock directory cannot mutate a session the first owns, and an explicit-list writer cannot start over it (real binary, fake OpenCode) | admit without the directory check; treat an empty list as absent; cache an admission across calls; list past the bound silently; skip the lazy lock |
| **S2** Detection and the one-screen init | probe, owner check (never another uid), credential order, inline validation, scheme-less URL, port search, root default, summary screen | a fake OpenCode on a test port: found, 401 then password file, 401 then wrong password re-asked, foreign owner refused (fake owner lookup), credentials never sent before the OpenCode signature and the owner check, **owner unknown (no `/proc` or no systemd) never auto-selects**, **a non-OpenCode service answering `200 {}` is not taken for OpenCode**, `/` and `$HOME` refused, the generated config always passes `config check`; **golden-output tests** of the summary screen (plain text, no colour, fixed width) | send credentials first; select a foreign-owner server; write a config after a failed validation |
| **S3** User service and `start`/`stop`/`status`/`uninstall` | systemd user unit and LaunchAgent renderers, a command runner with an injected `exec`, the restart guard and the read-only in-flight status field | the runner is a fake: exact argv recorded, never run as root, never a user-supplied unit name; a running execution blocks `stop` without `--force`; an unknown answer blocks it; `uninstall` removes only files it wrote (a marker header) and lists them first; no-user-manager falls back to the foreground | run through a shell; remove an unmarked file; restart with an unknown in-flight state |
| **S4** `connect` and the tunnel helper (**implemented**, experimental, D39) | the connector values screen, `--show-token` TTY rule, the origin certificate, the cloudflared supervisor with an injected process, the strict hostname parse, the remote-mode config write | a fake cloudflared prints a hostname: accepted only if it matches the exact pattern (a look-alike, a path, a port, an upper-case or a userinfo form is discarded); the config written is a valid remote config (`config check` clean); `--show-token` refused on a non-TTY; the consent text is shown before any process starts and declining starts nothing; no plaintext origin hop is ever configured; the token is in no output captured by the test | accept an unmatched hostname; skip the consent; print the token without a TTY; pass `--no-tls-verify` |
| **S5** `token rotate`, QUICKSTART and docs | rotation as in D through the restart guard; QUICKSTART rewritten around `init`, `start`, `connect`; `doctor` hints for tunnel URL drift | rotate writes a new file, never the old path, never prints; the old file is untouched; the guard blocks while an execution is in flight; the QUICKSTART commands exist in the binary (a test lists them against `--help`) | overwrite the old token file; print on rotate |

**S3 launchd note (R648-FIX-2, review #656 P2-4).** The LaunchAgent that `cirak start` writes keeps `RunAtLoad` but
sets `KeepAlive` false: an automatic restart would start a new writer lifetime without the ADR-010 fence (deployment
item 4; QUICKSTART section 1.4). The plist that `cirak init --install-service` writes keeps `KeepAlive` true (D30 /
ADR-027 section 2 item 5); that difference is deliberate and stays pending a maintainer decision.

**S4 implementation notes (`cirak connect`).** What the code does and the decisions it had to take; everything about the
real tunnel stays **U** (section 8).

- `cirak connect` without `--tunnel` never starts anything and writes nothing: for a remote config it prints the URL
  (`<public_origin>/mcp`), the header with the token **file** named, and a token line that says it is not shown; for a
  local config it explains that Claude cannot reach loopback and names the two ways (the experimental tunnel, or an own
  public host). The token is printed only with `--show-token` on a terminal (refused, and nothing started, when standard
  output is not a terminal, with or without `--tunnel`), or at the `Show the token now ...? [y/N]` prompt that appears
  only when both standard input and output are terminals; `--yes` never answers it; at most once per run.
- `cirak connect --tunnel cloudflared` (the only accepted kind): (1) refuses before any question when the setup cannot
  work (no config file; the config already names its own TLS files or a public origin that is not a quick-tunnel
  address, which `connect` will not replace; `server.listen` not loopback (the daemon's own remote rule forbids a
  wildcard, and the tunnel dials loopback); `token.expires` missing, passed or more than `min(limits.token_max_lifetime,
  168h)` away, or a token shorter than that lifetime needs: `connect` never extends a token's life, it tells the
  operator to rotate; `cloudflared` not in `PATH`); (2) shows the consent text and starts nothing on anything but `y` or
  `yes` (no terminal and no `--yes`: refused, text still shown); (3) takes the restart guard of decision E (an in-flight
  or unknowable execution refuses unless `--force`); (4) creates or renews the origin certificate (ECDSA P-256,
  self-signed, loopback names only, 90 days, `origin/` next to the config, key `0600`); (5) starts `cloudflared tunnel
  --no-autoupdate --url https://127.0.0.1:<port> --origin-ca-pool <cert>` without a shell, with an environment stripped of
  every `CIRAK_`, `OPENCODE_` and `BRIDGE_` name, and reads the hostname from its output as untrusted data (exact pattern
  only; the label `api`, which is cloudflared's own endpoint, is not a tunnel; a line naming two different addresses is
  refused; a 90 s limit); (6) writes `server.public_origin`, `server.principal` (an existing one is kept, else
  `claude-chat`) and `server.tls` into the config through a backup-and-atomic-replace, runs `config check` in process and
  restores the old config when it is refused; (7) stops and starts the Bridge through the S3 runner (a Bridge that
  cannot be stopped leaves the old config in place; with no user service manager it tells the operator to run `cirak
  start`); (8) prints the values and **stays in the foreground supervising the tunnel**. It never restarts the tunnel:
  when the process ends, or cloudflared announces a different address, it says so at that moment as a re-entry cost (the
  config still names the dead address; remove the connector, run `connect --tunnel` again, add it again) and exits 1; an
  interrupt stops the tunnel and exits 0 with the same note.
- No plaintext origin hop, `--no-tls-verify` or Host rewrite exists in the code (a source test pins it); the token is in
  no output, the config, the tunnel argument list or its environment.
- **Still U (section 8, operator evidence later, not claimed here):** that Claude accepts a `trycloudflare.com` URL and the
  self-signed origin hop; that cloudflared honours `--origin-ca-pool` for an IP origin, keeps the public Host, and that the
  flag names above match the installed version; that no standalone event stream is needed by Claude; real URL churn and
  edge behaviour; `systemd --user` and `launchctl` on real hosts; WSL2 without systemd. The tunnel stays labelled
  experimental in its own help text until that evidence exists.

Dependencies: S1 and S2 are independent; S3 before S4 and S5; S4 needs the S3 runner. S1 is the only security-critical
slice (independent review and negative tests, AGENTS.md); S4 holds the trust-boundary change and needs the same.

## 3. Alternatives not taken (summary)

- **Auto-detect and use a foreign-owned OpenCode** (a root server on `:4096`): rejected; the invoking user's own server
  only, otherwise an explicit flag.
- **Store the token in the OS keychain or print a QR code:** new dependencies and new places a secret lives; not needed to
  meet D38; the token file and the explicit show remain.
- **Ship or start OpenCode:** a non-goal (the project never installs or starts OpenCode).
- **OAuth instead of a fixed header:** the only thing that makes the connector itself friction-free (no remove and add),
  but it is a different product surface (ADR-019 option 3, a separately reviewed ADR); not in this ADR.
- **A GUI installer:** a non-goal.

## 4. Consequences

- A first setup is: install, `cirak init` (Enter), `cirak start`, `cirak connect --tunnel cloudflared` (one consent),
  paste two values into claude.ai. Five install attempts become, in the common case, four commands plus one paste.
- The default admission rule widens from "explicit session list and root" to "root, optionally tightened by a list". The
  residual risk of that is in A and needs the maintainer's explicit acceptance.
- A tunnel user accepts a third party that sees all MCP traffic, and re-enters the connector whenever the tunnel URL or the
  token changes. The ADR states this at the point of choice; it does not hide it.
- ADR-027's "init never starts anything" is narrowed to `init`; the new commands start and stop only the user's own
  service.

## 5. Non-goals

No GUI installer; no bundled OpenCode; no change to the remote-mode security invariants (TLS at the Bridge, exact host and
origin, bearer token, at most 168 h); no OAuth; no Lokman code; no automatic approval of any native permission.

## 6. Evidence and what stays unverified

Everything about the current code is **V** (read at `55fd330`). Everything below is **U** until run, and none of it is
claimed by this ADR: that Claude accepts a `trycloudflare.com` URL and a self-signed origin hop through a quick tunnel;
that cloudflared preserves the public Host to the origin and honours the origin CA pool; that no standalone event stream is
needed by Claude; that the user's plan offers request headers; behaviour of `systemd --user` and `launchctl bootstrap`
on real hosts; WSL2 without systemd. The acceptance evidence of section 8 is what turns them into V.

## 7. Open questions for the maintainer

All five questions of section 9 were **answered as recommended by D39 (2026-11-30)**; section 9 is kept as the record.

## 8. Acceptance evidence required before any slice is called released

- S1: the independent security review, the negative tests above, and a live check on a scratch OpenCode that a session
  outside the root is refused and one inside is admitted (real native E2E, recorded).
- S2: a run of `init` against a real OpenCode owned by the invoking user, golden output attached.
- S3: `start`/`stop`/`uninstall` on a real Linux user manager and a real macOS agent.
- S4: a real quick tunnel and a real Claude connector add, with the Host, event-stream and URL-churn behaviour recorded;
  until then the tunnel helper is labelled experimental in its own help text.
- S5: the QUICKSTART run end to end by someone who has not set it up before (the D38 test: how many attempts).

## 9. Questions for the maintainer (each with a recommendation)

1. **Accept A1 (root admission by default) and its residual risk?** Recommendation: **yes**, with the safeguards of A1 and
   the explicit-list H6 host untouched; A2 (read tools only) is the fallback.
2. **Accept a third-party tunnel (Cloudflare quick tunnel) in the opt-in `connect --tunnel` path?** Recommendation:
   **yes, opt-in only, behind the consent text, labelled experimental until S4's live evidence**; fallback (iii).
3. **May `start`, `stop` and `uninstall` run `systemctl --user` and `launchctl` (amending ADR-027's rule for those
   commands only)?** Recommendation: **yes**, user-scope only, never root, fixed argv.
4. **May the restart guard read an in-flight execution count through a new read-only admin or status field (slice S3)?**
   Recommendation: **yes**; without it `stop` and `rotate` cannot be made safe.
5. **Is OAuth for the connector (ADR-019 option 3) to be scheduled after v0.1.x?** It is the only way to remove the
   remove-and-add on every rotation and URL change. Recommendation: **yes, as its own ADR after S4's evidence shows how
   often the churn hurts.**

## Sources

Fetched or searched on 2026-11-30 unless stated.

- S1: Anthropic, "Get started with custom connectors using remote MCP", support.claude.com/en/articles/11175166
  ("Updated this week", no calendar date): public reachability from Anthropic's cloud, port 443, OAuth or request
  headers or no sign-in, the OAuth callback `https://claude.ai/api/mcp/auth_callback`, private-network allowlisting.
- S2: Anthropic, "Use connectors to extend Claude's capabilities", support.claude.com/en/articles/11176164 (search result
  only; not read in full).
- S3: Anthropic, "MCP tunnels", platform.claude.com/docs/en/agents-and-tools/mcp-tunnels/overview (no date shown):
  research preview, for the Claude API and Managed Agents, "not available as connectors in claude.ai".
- S4: Cloudflare, "Quick Tunnels", developers.cloudflare.com/tunnel/get-started/quick-tunnels/ (search summary of the
  page; the quoted limits are the page's own): no account or domain, a temporary `trycloudflare.com` URL that changes on
  every start, no uptime guarantee, 200 in-flight requests, server-sent events buffered at the edge, the optional email
  one-time PIN needs an interactive browser, port 7844 egress.
- S5: this repository at `main` `55fd330`: `cmd/cirak/init.go`, `cmd/cirak/initservice.go`, `cmd/cirak/main.go`,
  `internal/security/policy.go`, `internal/security/remote.go`, `internal/mcp/server.go`, `internal/mcp/discovery.go`,
  `internal/lifecycle/config.go`, `docs/QUICKSTART.md`, `docs/CONTRACTS.md`, `docs/H3_CONNECTOR_GUIDE.md`.
- S6: ADR-012, ADR-019, ADR-020, ADR-022 (sections 3.2 and 12), ADR-026, ADR-027, ADR-028 of this repository.
- S7: issue #117, comment of 2026-11-30 (maintainer install feedback on v0.1.0-rc.1, items 1 to 5), read as data.
- S8: `AGENTS.md` security invariants of this repository.
- S9: the issue #641 task text (decision D38), read as the instruction.
