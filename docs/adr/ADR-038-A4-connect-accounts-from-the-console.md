# ADR-038 Amendment A4: connect Claude, GitHub and OpenCode from the console (D99)

Date: 2026-12-23. Status: **ACCEPTED** (D100, the maintainer's decision of 2026-12-23, with the four answers below; the proposal was task #1593, PR #1599, **docs only**). It extends ADR-038 A2 (harness profiles, section 2.2 secrets, 2.3 Claude
authentication, 2.4 applying a profile) with a **Connections** part of the profile page: the maintainer presses **Connect**, opens a link, approves in his own browser, and the credential lands in the profile's secret store without his ever
handling it. The record still changes no default, no key and no D-item; the slices of section 9 build it, CN1 first (task #1623).

**The four answers of D100.**
1. **DQ-1 (a):** the Claude helper runs **only** in a throwaway container on the rootless daemon; there is no host-mode helper.
2. **DQ-2 (b):** the GitHub device flow is built as an **additional, labelled** class ("all my repositories"), per profile, never the default; D79's fine-grained token is unchanged; the maintainer registers the OAuth app once.
3. **DQ-3 (a):** the connect routes share `console.profiles_socket`.
4. **When a Connect button is enabled (this changes section 7):** the **same rule as the secret form** (`profilesService.ownerGate`: OpenCode does not run as the Bridge's uid, and the profiles socket is on), plus a helper runtime for the Claude buttons. The worker-uid rule of D91 (`workersUIDGate`) does **not** apply to Connect: the token lands in the same store as a pasted one. **Residual accepted by the maintainer:** a host worker of the Bridge's own uid can read the stored token, as it can a pasted one. D91 is unchanged for "Add worker".

**Evidence base.** Facts about Cirak are read from `main` `c775cf4` (2026-12-23), cited by file or identifier. Facts about the three vendors' tools are from **one read-only fetch of the official pages
listed in section 12 on 2026-12-23** (a subagent whose output was treated as data); where a page does not say a thing, this record says **NOT STATED** and marks it **UNVERIFIED**. **Nothing was run**: no
login, no `claude`, `gh` or `opencode` binary (not even `--help`: the flags below are from the vendors' reference pages, not from the binaries on this host), no daemon, no live Bridge. Every UNVERIFIED item a
slice depends on has a "does not ship" outcome in section 9, and the one probe the maintainer must run once is in section 3.5.

## 0. Summary

| # | Topic | Proposal |
|---|---|---|
| 1 | Page | A **Connections** card per profile with one row per account (Claude, GitHub, OpenCode providers): state, expiry, **Connect** / **Reconnect** / **Disconnect**; wireframes in section 10. |
| 2 | Claude | A **bounded helper** (a throwaway container of the workspace image, its own pseudo-terminal) runs `claude setup-token`; the Bridge shows the approval link, forwards a pasted code only if the CLI asks, takes the token **into the store** and ends the helper. Option B (`claude auth login` into a seeded directory) uses the same helper. Nothing is logged or left behind (3.3). |
| 3 | GitHub | The **device flow** (link plus one-time code, no paste), spoken by the Bridge itself to GitHub's documented endpoints; a different **credential class** from D79's fine-grained token, offered beside it and never the default (4). |
| 4 | OpenCode | The existing write-only secret form plus a guided row per provider so that nobody needs the docs (5). No helper. |
| 5 | Renewal | Warnings at 30, 7 and 0 days, **Reconnect**, and a table of which workspace picks the new credential up when (6). |
| 6 | Where | A table of deployments against buttons, and the closed words the page shows where a button is absent (7). |
| 7 | Threats | Eight rows (8). |
| 8 | Slices | CN1 to CN7 with measurable acceptance (9). |
| 9 | Questions | Three DESIGN-QUESTIONs with recommendations (11). |

## 1. What exists

- **The store and the forms (A2 HP1, A2 section 10).** A profile holds secrets (`<state_dir>/profiles/secrets/<profile>/<name>`, 0600, printable ASCII of at most 1 024 characters), set, replaced or deleted through the console's
  write-only forms on `console.profiles_socket`. The console shows only a fingerprint, the set-at time and the expiry; the largest expiry the store accepts is `maxExpiryYear` (10 years) and it refuses an expiry in the past (`PutSecret`
  in `internal/profiles/store.go`).
- **Two names are reserved for Claude** (A2 HP3, `claudeTokenName` and `claudeCredsName` in `internal/workspace/docker/profile.go`): `claude_oauth_token` (option A, read by the wrapper in the workspace and put in the `claude` child's
  environment only) and `claude_credentials` (option B, the seed of the workspace's `claude` directory). A profile holding both is refused. The OpenCode editor refuses them as key references (A2 section 15).
- **A GitHub login is a secret** (the example name in the store's own tests is `github_token`), delivered as the `gh` host file (A2 2.1 (c)); D79 is one fine-grained token per worker and repository.
- **The same-uid rule.** `profilesService.ownerGate` (`cmd/cirak/profilessocket.go`) asks the ADR-040 3.1 rule `extensionsOwnerGate` on every page and every change: the form is refused (`same_user`, `owner_unknown`)
  while the OpenCode listener runs as the Bridge's own uid or its owner cannot be determined (`cmd/cirak/opencodeuser.go`). The workers socket asks a second rule, `workersUIDGate` (`cmd/cirak/workersocket.go`): in host
  mode the only mode with a Claude worker is `harness.claude.mode single_user`, where the Claude CLI is a child of the Bridge **under the Bridge's own uid** (`prodWorkerUIDs`), so adding a worker from the console is refused
  (`workers_same_user`); in container mode the setting does not exist yet (DESIGN-QUESTION of task #1481, so the gate fails closed there too).
- **Expiry display and warnings** are A2 2.4 (30, 7 and 0 days; the console and `cirak doctor`), built in HP1.
- **No Connect exists today.** Every credential reaches the store as a value the operator typed or pasted, or (GitHub) by `cirak worker add --gh-from`.

## 2. The Connections card

One card on the profile page (`/profiles/{name}`), above the Secrets card. One row per account the profile can hold; each row has the same five parts, so the page needs no explanation:

1. **Account and what it is for** (one line: "Claude: lets the workspaces' Claude Code run on your plan").
2. **State**, one of a closed set: `not connected`, `connecting` (with a count-down), `connected`, `expiring` (30 days or fewer), `expired`, `unavailable` (the closed word of section 7 and one sentence).
3. **Until** (the expiry, with its source in words: "set by you", "one year from connecting (assumed, the CLI does not say)", "read from the CLI").
4. **Buttons:** **Connect** (state `not connected`), **Reconnect** (from `expiring` on, and always offered as a smaller button), **Disconnect** (deletes the secret; it says that revoking at the source is the account's, with the link).
5. **A line of help in plain words**, not a link to a manual: what happens when you press the button, where you will be taken, what you will see, what to compare ("the code on GitHub's page must be the code shown here").

The card reads state only (`GET`, a read model: the names, fingerprints, set-at, expiry, the connect state word); it never carries a value, a code or a link target the Bridge did not construct from an allow-list (3.2).

## 3. Claude

### 3.1 What the vendor documents (section 12)

`claude setup-token` "prints the token to the terminal without saving it", after the user approves access in the browser, a "one-year OAuth token" that needs a Pro, Max, Ultra, Team or Enterprise plan, is set as
`CLAUDE_CODE_OAUTH_TOKEN`, and "can't establish Remote Control sessions or fetch claude.ai connectors". `claude auth login` signs in (`--email`, `--sso`, `--console`); `claude auth status` prints JSON with `configDirectory`,
`authMethod` and `loginExpiresAt` (`--text` for people; exit code 0 logged in, 1 not). On Linux the stored login is `~/.claude/.credentials.json`, mode 0600, under `CLAUDE_CONFIG_DIR` when set. The login page may show a code
instead of redirecting back, "Paste code here if prompted". **NOT STATED:** whether `setup-token` itself asks for a pasted code, the exact prompt text, the token's prefix and length, whether the CLI needs a localhost callback port,
whether it echoes the token once or twice, what it does without a terminal.

### 3.2 The helper

The Bridge runs the command in a **bounded helper**, never in its own process and never as a host child:

- **A throwaway container** of the pinned workspace image (the toolchain with the pinned `claude`, A1 section 4) on the same rootless `cirak-ws` daemon, created by the Bridge through the Engine API with: no bind mounts at all
  (a tmpfs `HOME` and a tmpfs `CLAUDE_CONFIG_DIR`, size-bounded), read-only root filesystem, all capabilities dropped, `no-new-privileges`, a pids limit and a memory limit, the **workspace egress list** (so the CLI can reach
  its vendor and nothing else; whether that list allows the vendor's hosts is UNVERIFIED, section 9 CN2), a label `cirak.connect=1`, `AutoRemove`, and a hard wall-clock timeout (10 minutes) plus an idle timeout (120 seconds
  after the approval). **The container's own main process is an idle one** (the image's own no-op wait, never the CLI) **and its log driver is `none`** (`LogConfig` type `none`), so the daemon keeps no log of anything the helper prints; the command runs only as an **exec**, and the link, the code prompt and the token exist **only in that exec's attached stream**. If the CLI were the container's `Cmd`, its output (link and token) would land in the daemon's json-file log: that is why it is not. **This needs an Engine change:** the Engine starts an exec with a body of `{"Detach":false,"Tty":false}` (`internal/workspace/docker/engine.go`, the exec start, line 335 on `35ff956`), so CN2 adds an exec start with `Tty: true` and keeps the existing non-pty one unchanged for every other caller.
- **Its own pseudo-terminal.** The command runs as an exec with `Tty: true` (the Engine API's exec with a pty; one attached stream carries output and input). `TERM=dumb`, `NO_COLOR=1`, no terminal size beyond 200 columns, the
  terminal's echo **off** before any input is written (so a pasted code is not echoed back into the stream). The environment is the whole of it: `HOME`, `CLAUDE_CONFIG_DIR`, `PATH`, `TERM`, `NO_COLOR`, the runner's own switches `DISABLE_AUTOUPDATER=1`, `DISABLE_UPDATES=1` and `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1` (so the helper's CLI attempts no update and no telemetry traffic, as every run of the runner), a no-op `BROWSER`
  (that the CLI honours `BROWSER` is UNVERIFIED; the helper has no browser either way, so the CLI can only print the link). **No credential of any kind is given to the helper**, and its argv is the fixed command.
- **A closed reader.** The Bridge reads the stream through a bounded reader (64 KiB total, then the helper is ended with `connect_output_too_long`), strips terminal control sequences, and recognises only **three line shapes**:
  an **approval link** (`https://` only, and a host that is **a listed suffix or ends with a dot and a listed suffix, at a label boundary**: `claude.ai`, `claude.com`, `anthropic.com`, `x.claude.ai` pass, `evilclaude.ai` and `claude.ai.evil.com` do not; compared in **lower case**; **ASCII only**, so any non-ASCII or `xn--` (IDN, punycode) host is refused; no userinfo, no port, no IP literal, no whitespace or control character, at most 2 048 characters; anything else is
  discarded and counts as a failed connect), a **prompt for a code** (a fixed phrase, the one the probe records, 3.5), and the **token** (the fixed prefix the probe records, followed by printable ASCII up to the
  store's 1 024-character limit, ended by a line end). Every other line is dropped unread: nothing is kept, parsed further or logged.
- **The link is shown, never followed.** The Bridge never fetches, resolves or opens it (CN2 pins the allow-list with a table of hosts and pins "never fetched" with a counting HTTP client that sees 0 requests during a connect). The card shows the link as text with a **Copy** and an **Open** button (`target="_blank"`, `rel="noopener noreferrer"`), constructed by the Bridge from the matched line; the Bridge
  does not fetch it, and the page never auto-opens it.
- **The code, if the CLI asks.** The card then shows one field (type `text`, `autocomplete="off"`, `spellcheck="false"`, `maxlength` 256) and a **Send** button. The code is a one-time authorisation code, short-lived
  and **treated as a secret**: it is posted once to the console's own route (3.4), written to the pty's input, never echoed, never put in an audit line, an error or a response, and the field is cleared as the secret form's
  value is today (`dashboard-profiles.js`). It is accepted **only while the connect is in state `connecting` and the prompt line was seen**; at any other time the route answers `connect_not_waiting`.
- **The token goes into the store, not to the browser.** The reader hands the token to the store's own `PutSecret` path (name `claude_oauth_token`, expiry: now plus 365 days, marked in the row as an assumption, A2 2.3),
  the buffer is zeroed, the exec is killed, the container is removed (`AutoRemove`, and a `Remove` by the Bridge when it did not happen). **The token never crosses the proxy and never reaches the browser**: the only
  things the proxy and the browser ever see are state words, the link, and the one code the operator himself pasted.
- **One at a time.** At most **one** connect is active in the whole Bridge (`connect_busy`, with the seconds left of the active one); a second press, from another tab or another operator, is refused, not queued.
- **At start** the Bridge removes every container labelled `cirak.connect=1` (an orphan of a crash) before it serves the page; a restart ends a connect and the card says `not connected` again.

### 3.3 Leaving nothing behind

| Where | What is there | How it is kept clean |
|---|---|---|
| A log, the journal, the AUDIT-01 lines | the state words only (`connect_started`, `connect_waiting`, `connect_stored`, `connect_failed:<word>`, `connect_cancelled`, `connect_timeout`), the profile, the account, the time; **never** a link, a code, a token, a line of the stream | the reader has no logging call that takes stream bytes (a test greps the call sites); canary test |
| A transcript | none: a connect is not a harness session, and **no Chat or MCP tool starts, reads or completes one** (A2 2.5; no MCP schema has a connect field) | the tool-schema test of A2 HP1 gains the three words |
| A file | none on the host (the helper has no mount; its tmpfs dies with the container); in the store only the secret file, 0600, as for any secret | an acceptance test lists the host paths the fake daemon was given |
| The process list | the helper's argv and environment carry no secret (above); the Bridge's own argv and environment are unchanged (A2 2.2) | the fake daemon records the create body: no secret-shaped value in `Cmd`, `Env`, `Labels` |
| The Bridge's memory | the reader holds the token and the code in `[]byte` buffers and zeroes them, **but** the store's entry point `PutSecret(profile, secret, value string, replace bool, expires time.Time)` (`internal/profiles/store.go:511`) takes an immutable Go `string`, which cannot be zeroed and lives until the garbage collector frees it; so the token is in memory as a `string` for as long as that takes, not "well under a second". CN3 either adds a `[]byte` entry point to the store or states this as the residual; the record does not claim more. **Residual:** the Go runtime can leave copies in memory it did not zero, a core dump or swap could hold them, and the proxy in front of the console terminates TLS and sees the pasted code (never the token) | stated, not solved; `docs/deploy/CONSOLE.md` already tells the operator that the proxy must not log bodies (A2 2.2) |

### 3.4 Routes

These are the **only new write surface** (DESIGN-QUESTION 3 is whether they share `console.profiles_socket`): `POST /profiles/{name}/connect/{account}` (start), `POST .../connect/{account}/code` (send the pasted code), `POST
.../connect/{account}/cancel`; and one **read**, `GET /profiles/{name}/connect/{account}` (the state word, the link when the CLI printed one, the seconds left; never a value). `{account}` is one of `claude`, `claude_login`, `github`. They
take the same console gate as every write (ADR-031: the fixed header `X-Cirak-Console-Action`, same origin, bounded body, 4 KiB at most), and a refusal carries the status text only (ADR-031 section 3), so the page maps statuses and the
closed words of section 7 to sentences. The audit line has the same shape as the secret forms' (no value).

### 3.5 The probe the maintainer runs once (UNVERIFIED until then)

Nothing in 3.2 about the CLI's prompts is verified. One run, on a throwaway Linux machine or a throwaway container (**never** the host's real configuration, never a shell with a real `~/.claude`), with `HOME` and
`CLAUDE_CONFIG_DIR` set to fresh temporary directories, under a pseudo-terminal (for example `script -q /dev/null -c 'claude setup-token'`), a **fresh account session that he is willing to revoke afterwards**. Record, and
**never paste the token itself anywhere** (its first characters up to the first digit and its length are enough):

1. Does the CLI print a link and wait, or does it try to open a browser, or does it refuse without a terminal? Does it print the link whole on one line? (`TERM=dumb`, `NO_COLOR=1`, `BROWSER=/bin/true`.)
2. After approving in a browser on **another machine**, does the CLI finish by itself or does it ask for a pasted code? The **exact prompt text** of that line.
3. The token's prefix and length, and whether it is printed once or twice (and whether a pasted code is echoed with the terminal's echo on).
4. The exit code, how long the CLI waits, and what ends it at `Ctrl-C` and at no approval after ten minutes.
5. The list of files under the temporary `HOME` before and after (it must be empty of credentials: the page says the token is not saved).
6. With `CLAUDE_CODE_OAUTH_TOKEN` set to that token in a second shell: `claude auth status` (JSON): `authMethod`, whether `apiKeySource` is `none` (A2 2.3 item 2, the init check `i.APIKeySource != "none"`), and one worker-profile run.
7. Then `claude auth login` in a second fresh directory: the prompt shapes (a link, a code), the file it writes, its mode, `claude auth status --text` and the JSON keys (`loginExpiresAt`), and whether `Sign-in ends:` appears.
8. Whether the vendor's hosts are reachable under the workspace egress list (a one-line `curl -sI` of each host named by the link, from a probe workspace).
9. The same one run under **no terminal** (stdin from `/dev/null`): does it refuse with a readable message? (This is what the helper sees if the pty failed.)

The answers become the three fixed shapes of 3.2 and the "does not ship" rows of CN3 and CN4.

### 3.6 Option A or option B, compared

| | **A: `setup-token`** | **B: `auth login` into a seeded directory** |
|---|---|---|
| What the helper takes out | one printed token | a file (`.credentials.json`) from the helper's tmpfs, read through the Engine API's archive endpoint, 0600 |
| Stored as | `claude_oauth_token` (read by the wrapper into the child's environment only) | `claude_credentials` (seeds each new workspace's `claude` directory; never bound, A2 2.3, HP3) |
| Lifetime | one year, **not readable from the CLI** (the row says "assumed") | the login's own; `claude auth status` can print `loginExpiresAt`, so **the true expiry can be read** in the same helper and stored |
| Scope | inference only; no Remote Control, no claude.ai connectors | the account's: connectors and account plugins (D81) |
| Many copies | one value, read-only file, nothing refreshes it | **UNVERIFIED:** a refresh may rotate tokens and invalidate the other copies |
| Blast radius if read in a workspace | narrower, revocable | wider |
| Page position | **Connect** (primary) | **Connect with a full account login** (secondary, one line saying when to pick it) |

**Recommendation:** build A first (it is D92 item 1's candidate) and B on the same helper after it; both stay behind the probe of 3.5 (items 2, 6 and 7).

## 4. GitHub

### 4.1 The flow

GitHub documents a **device flow** (section 12): the app posts `client_id` (and `scope`) to `https://github.com/login/device/code` and gets a `device_code`, a `user_code` (8 characters with a hyphen), the
`verification_uri` (`https://github.com/login/device`), `expires_in` (default 900 seconds) and the minimum polling `interval`; the user opens the link and types the code; the app polls
`https://github.com/login/oauth/access_token` with `grant_type=urn:ietf:params:oauth:grant-type:device_code` at no faster than `interval`; the answers are `authorization_pending` (keep polling), `slow_down` (add 5 seconds),
`expired_token` (start again), `access_denied` (the user cancelled); "the `client_secret` is not needed for the device flow", the flow "must first be enabled in your app's settings", and it is rate-limited (50 submissions an
hour per application).

**The Bridge speaks it itself**, as a plain HTTPS client with a bounded response size and a deadline: no `gh`, no pty, no screen scraping, so nothing about a CLI's prompts is unverified here. It needs one thing the maintainer
provides once: the **`client_id`** of an OAuth app he registers under his own account with the device flow enabled (it is public, not a secret; `console.github_client_id` in the gate's configuration, a prepared change
to `docs/deploy/CONSOLE.md`, not made here). The card shows the `user_code` large, the link (`verification_uri` only, constructed by the Bridge, never taken from a response when it differs), the seconds left, and the sentence
**"Open this link only if you pressed Connect just now, and enter exactly this code. GitHub shows the name of the app you are approving."** On `access_token` the token goes into the store as one more secret (name `github_token`,
expiry: none stated by GitHub for an app registered before the change below, so **none**, displayed as "no expiry set by GitHub; reconnect or revoke at github.com/settings/applications").

### 4.2 Scopes, and how it differs from a fine-grained token (D79)

**Scopes.** The OAuth scope that lets `git` and `gh` read and write repositories is `repo`; the page that defines the scopes returned **404** when this record was written (section 12); **CN5 read it again on 2026-12-24 and it answered** (section 14), so the reach of `repo` is now stated by the vendor and is no longer UNVERIFIED. Still unverified in this paragraph: the exact reach of `repo`, `read:org` and `gist` is
**UNVERIFIED** here. `gh auth login --with-token` documents "`repo`, `read:org`, and `gist`" as the minimum for a token given to `gh`; its default scopes for `--web` are **NOT STATED**. **Proposal:** request `repo` only
(no `read:org`, no `gist`, no `workflow`; a push that changes a workflow file is refused by GitHub without `workflow`, and the card says so in one line), and add scopes only through a reviewed change of the card.

| | **D79 fine-grained token (as built)** | **Device-flow OAuth token (this record)** |
|---|---|---|
| Reach | the repositories chosen when the token was made ("only select repositories"); organisation resources need the organisation's approval ("pending" until reviewed) | **every repository the maintainer's account can access** through `repo`, organisations included where they allow the app: **his own account's reach**, which is what the maintainer wants for workers |
| Lifetime | the expiry chosen at creation (an organisation may block "infinite"); the store records it | an OAuth app registered before 2027-01-05 may issue a token with no expiry; "starting January 5, 2027, newly registered … OAuth apps … will only support expiring user access tokens" (eight hours, refresh token six months without use) |
| Steps | the operator creates it at github.com and pastes it | link plus code, **no paste**; the token never touches the browser or the operator |
| Least privilege (D79) | **yes**: one token per worker and repository | **no**: one broader credential for the profile; any code in a workspace of that profile can push to any repository of his |
| Revocation | at github.com, per token | at github.com/settings/applications, for the app as a whole |
| Where it is held | profile secret, delivered as the `gh` host file | the same |

**D79 is not changed**: it stays the default and the recommended class for any profile of a template that runs code the maintainer did not write. The device-flow token is an **additional, labelled class**, offered per profile as
**"Connect GitHub (all my repositories)"** under the fine-grained paste form, with the table's row "least privilege: no" in a line of the card. Whether to offer it at all is **DESIGN-QUESTION 2**; `untrusted` templates
may not use a profile with a secret (D92 item 3) and so never reach it.

### 4.3 Renewal

A token with no expiry shows **"no expiry known"** and the card warns after 365 days of age as a reminder only. If the maintainer registers the app after 2027-01-05, or opts in to expiring tokens, GitHub returns `expires_in` and a
`refresh_token`; the Bridge then stores the refresh token as a second secret (`github_refresh`) and refreshes the access token **an hour before** its expiry (slice CN7), and the card shows the access token's expiry. A refresh that
GitHub refuses turns the row to `expired` with **Reconnect**. How a refresh is made is the vendor's documented grant and is **not specified further here** (CN7 reads that page when it is built, and does not ship without
it).

## 5. OpenCode provider keys

There is **no helper and no login**: OpenCode's own `/connect` and its stored credentials are not used (their storage location is NOT STATED on the pages read, and a credential stored by OpenCode in the workspace would
bypass the store). A provider key is a **write-only** secret of the profile, referenced from the body (A2 sections 14 and 15).

What the card shows so that nobody needs the docs, **per provider named in the body**:

- One row per provider in the OpenCode body: the provider's name, **the secret its `apiKey` refers to**, and its state: `key set` (fingerprint, set-at, expiry), `key missing` (the reference names a secret the profile does not hold:
  shown in the warning colour with the button **Set the key**), or `refused` (a reserved name, with the A2 section 15 sentence).
- **Set the key** opens the existing secret form with the name filled in from the reference and the field focused; the value is typed once, sent once, cleared (as today). There is no second place to put it.
- **Add a provider** (a closed list: `anthropic`, `openai`, `openrouter`, `google`, `a custom provider`): one field for the key and one for an optional reminder date (provider keys do not expire by themselves; the
  default is none). The card sets the secret `<provider>_key` and then adds the provider to the body with `{"secret":"<provider>_key"}` through the two existing routes; if the second fails the secret remains and the card says
  **"key stored, not yet used by the body"** (the Secrets card already lists every secret).
- A short fixed text under the card: **"The key is stored here, written once and never shown again. OpenCode reads it from a file the Bridge makes for each new workspace; keys you change reach new workspaces and, after a
  restart, running ones."** No link to a manual.
- The vendors' key pages are a static table in the page's source (provider name to the page where a key is made, to be written by the slice from the vendors' own pages), never fetched.

## 6. Renewal and expiry

- **Warnings** at **30, 7 and 0 days** (A2 2.4), in three places: the row's state, a banner at the top of the profile page and of the profiles list, and `cirak doctor`. A row `expired` also blocks nothing silently: a workspace start
  that needs the credential is refused with the closed reason A2 2.4 already defines.
- **Reconnect** runs the same flow as Connect and **replaces** the secret (the profile's version rises, A2 2.4). **Disconnect** deletes it. Neither can run while a connect is active (`connect_busy`).
- **Who picks a new credential up, and when:**

| Credential | New workspaces | A running workspace |
|---|---|---|
| Claude token (A) | at create | **on restart** (the render re-binds the file at start; the wrapper reads it at each `claude` start) |
| Claude login (B) | at create (the seed) | **never overwritten**: a restart keeps the login the CLI may have refreshed (A2 HP3 as built); the card says "reaches new workspaces only" |
| GitHub | at create | on restart (the `gh` host file is re-rendered) |
| OpenCode keys | at create | on restart (the rendered `opencode.json` is re-rendered; A2 section 14) |

  The page shows each workspace's **stale** marker (A2 2.4) and, on the Connections row, the count: "3 workspaces use an older credential: restart them to apply".

## 7. Where each button is allowed

The Connect buttons need two things the existing forms do not all need: a **helper runtime** for the two Claude buttons (a daemon to run the throwaway container; GitHub's device flow needs none, only HTTPS egress from the Bridge), and the same assurance the secret forms need: that no harness runs at the Bridge's uid on the harness server's side (the stored secret is 0600 and owned by that uid; that is the reason of A2 2.2's same-user rule).

**The rule (D100 item 4, as built in `internal/profiles/connect.go`):** a Connect button is enabled when **the profiles socket is on and the same-uid gate (`profilesService.ownerGate`, the ADR-040 3.1 rule `extensionsOwnerGate`) is clear** and, for the two Claude buttons, **a helper runtime is configured** (the docker provider). The word shown is the **first** failing one in this order: `socket_off`, then the owner gate's (`same_user`, `owner_unknown`), then `no_helper_runtime` (the two Claude buttons only), then `not_built` (the account's Connect does not exist in this Bridge yet). An owner word nobody knows fails closed as `owner_unknown`. The Claude-worker uid rule (`workersUIDGate`, D91) is **not** asked: with it, no Connect would be enabled anywhere today (host mode never clears it, container mode has no worker uid yet), and D100 item 4 chose to accept the residual instead. D91 stays as it is for adding a worker.

The matrix is the rule for every deployment shape that matters, 7 rows by 4 columns plus the word the page shows today. "enabled" is what the rule gives once the account's slice exists; **today only GitHub's is built** (CN5; Claude: CN3 and CN4 are not), so the page draws the GitHub button where the rule enables it and says `not_built` for Claude where the rule would enable one (no dead button). GitHub has one word more, `no_client_id`, tried after the gates and before "enabled": `console.github_client_id` (A4 4.1) is not set, so a deployment the gates refuse says the gate's word, not this one. A test (`internal/profiles/connect_test.go`) computes every cell of this table from the function and fails if one is edited without it.

| Deployment | OpenCode key form (as today) | Claude Connect (A, B) | GitHub Connect | Page shows today |
|---|---|---|---|---|
| The profiles socket is not configured, or the process is read-only | absent (`socket_off`) | absent (`socket_off`) | absent (`socket_off`) | `socket_off` |
| The harness server runs as the Bridge's own user | absent (`same_user`) | absent (`same_user`) | absent (`same_user`) | `same_user` |
| The owner of the harness server cannot be determined | absent (`owner_unknown`) | absent (`owner_unknown`) | absent (`owner_unknown`) | `owner_unknown` |
| Host mode, the harness server as another user, no helper runtime | enabled | absent (`no_helper_runtime`) | enabled | Claude `no_helper_runtime`, GitHub `enabled` |
| Container mode, the harness server as another user, a helper runtime | enabled | enabled | enabled | Claude `not_built`, GitHub `enabled` |
| The profiles socket off **and** the harness server as the Bridge's own user | absent (`socket_off`) | absent (`socket_off`) | absent (`socket_off`) | `socket_off` |
| The harness server as the Bridge's own user **and** no helper runtime | absent (`same_user`) | absent (`same_user`) | absent (`same_user`) | `same_user` |

The closed words are the same ones the forms use (`same_user`, `owner_unknown`, `socket_off`) plus three new ones, `no_helper_runtime`, `no_client_id` and `not_built` (`workers_same_user` is **not** a Connect word). A refusal in the gate carries the status text only (ADR-031 section 3), so the page maps the status and the read model's word to the sentence; an empty or unknown word is read as the fail-closed one. **The two last rows pin the order**: the first failing word wins. **A limit:** a read-only process that has the socket configured is not told apart from a configured one by the page's source (the socket is then simply not opened and a POST answers 502): `socket_off` names the unset socket.

## 8. Threats

Added to ADR-038 10.2 and 10.5 (the numbering there is not repeated).

1. **A hostile page or repository starts a login.** A connect is started only by the console's own write route behind the console gate (header, same origin, the maintainer's session); no repository content is rendered as
   active content in the console, and no Chat or MCP tool can start, read or complete a connect (3.3). A page in another tab cannot send the fixed header across origins. **Residual:** none beyond the console's own XSS posture
   (ADR-031, the page's CSP).
2. **A phished code.** The classic device-flow attack: someone else starts a flow and tells the maintainer "enter this code at github.com/login/device". Mitigation: the Bridge starts a flow **only on his press**, the card
   says to approve only the code shown on this page and only "if you pressed Connect just now", and GitHub shows the app's name; a code pasted into the Claude field is accepted only in state `connecting` and only once. **Residual:**
   a maintainer who types a stranger's code into GitHub gives the stranger a token for **their own** flow, not his; the Bridge's flow gets no token, which is visible as a timeout.
3. **Two logins at once.** One connect at a time in the whole Bridge (`connect_busy`); a second press is refused, not queued; a code or a cancel for a connect that is not the active one is `connect_not_waiting`.
4. **A helper that hangs.** The 10-minute wall clock, the 120-second idle timeout after the approval, **Cancel**, a Bridge-side kill and `Remove` of the container, and the orphan sweep at start; the card never stays in `connecting` past the deadline.
5. **The token in memory and in the proxy.** Section 3.3: the reader's `[]byte` buffers zeroed, the store's `string` copy not (stated there), never logged, never sent to the browser; the proxy sees only the pasted code. **Residual:** runtime copies, a core dump and swap (stated, not solved).
6. **The helper reaches more than it should.** No mount, no credential, the workspace egress list, dropped capabilities, a pids and memory limit, a read-only root. **Residual:** the egress list may need the vendor's hosts, which widens the list for the
   helper's own duration (UNVERIFIED, CN2).
7. **The link is a lure.** The link is taken only from a line the reader matched, on an allow-list of the vendor's suffixes, shown as text, never fetched or followed by the Bridge; the GitHub link is constructed, not read.
8. **A reconnect replaces a good credential with a bad one** (the maintainer approves the wrong account). Mitigation: the row shows the account the credential belongs to **when the vendor says it** (`claude auth status` for option B; GitHub's `GET /user` for the device-flow token, one call
   made with it, the login name stored as the secret's label, never the token); a mismatch with the previous label is shown as a warning before the old secret is replaced (the new one is held until the operator confirms, for at most 60 seconds: **in the helper for a Claude credential, and in the Bridge's own memory for a GitHub token, which has no helper**. That hold is the one place a token waits, and it is a **residual**, longer than the instants of 3.3: a core dump or swap in that window could hold it). **Not built in CN5 (FIX-CN5, D108 item 3):** for GitHub neither half of this mitigation exists: the account's name (`GET /user`) is not read or shown, and there is no 60-second hold, so a reconnect replaces the token at once. What stands in their place: the GitHub row says **before the press**, when a `github_token` is held, that Connect replaces it and that the new token reaches all repositories; the audit line names the operator and the new fingerprint. The threat is open for GitHub until a later slice builds the label.

## 9. Slices

New names, so they do not collide with W, HP, UP, CS, AG, CC or KS. All are built and tested against **fakes** first (a fake daemon, a fake CLI that prints scripted lines, a fake GitHub server on `httptest`); none ships before the probe of 3.5 for the Claude ones.

| Slice | Content | Measurable acceptance | Does not ship |
|---|---|---|---|
| **CN1** | the Connections read model and card, the state words and the expiry banners, the matrix of section 7 as a function, the three new words in the MCP schema test (`connect`, `device_code`, `user_code`: no tool or schema may mention them), the ADR-031 amendment of the four route templates | one test per cell of the matrix of section 7 (7 rows by 4 columns, 28 cells) with the exact word, so that a cell cannot be edited without a test failing; 0 values in any response (canary); banners at 30, 7 and 0 days; the card at 1 440 px and at 390 px with no horizontal scroll (the dashboard's existing layout test and `scripts/ui/phone-check.js`); the dashboard script sum is unchanged (the card has no script) | no Connect button is drawn: every account says `not_built` until CN3, CN4 and CN5 add their handlers together with their routes; the four templates are refused by the gate until then |
| **CN2** | the helper runtime against the fake daemon: create body, pty exec (an `Engine` exec start with `Tty: true`, the existing `"Tty":false` one unchanged), bounded reader and the three line shapes, single-flight, timeouts, orphan sweep | the create body has no bind, no secret-shaped value in `Cmd`, `Env`, `Labels`, its `Cmd` is the idle process and its `LogConfig` type is `none`; the helper `Env` is exactly the list of 3.2 (including the three runner switches); a 64 KiB + 1 stream ends the helper; a table of hosts pins the allow-list (accepted: `claude.ai`, `x.claude.ai`; refused: `evilclaude.ai`, `claude.ai.evil.com`, an upper-case spelling that is not lower-cased first, an `xn--` host, a host with a port or userinfo, an IP literal, `http://`) and a counting HTTP client sees **0** requests during a connect; two starts: the second is `connect_busy`; a hung helper is removed within the timeout +1 s; a crash leaves 0 labelled containers after the sweep | **UNVERIFIED:** the pty exec's behaviour on the real daemon, and that the egress list lets the vendor's hosts through; **DESIGN-QUESTION 1 (where the helper runs) and 3 (the routes' socket) answered by the maintainer** |
| **CN3** | Claude option A on the helper: the fixed prompt and token shapes, the code route, the store write | a fake CLI prints a canary token (and the store gains a `[]byte` entry point, or the test says that it has not): the canary is in **none** of the journal, the audit lines, any response, any file, the helper's `Cmd` and `Env`, and in the store exactly once with 0600; the code is never echoed; the helper is removed in every outcome (stored, cancelled, timeout, refused) | the whole of it behind the probe 3.5 items 1 to 6; **DESIGN-QUESTION 1 and 3 answered**; and the token's path into the store is either a `[]byte` entry point or the residual of 3.3 stated in the slice's own review |
| **CN4** | Claude option B (`claude_credentials`) on the same helper, the archive read of the file, the stored `loginExpiresAt` | the file is read once from a fake archive, mode 0600, never returned; the expiry comes from the CLI's JSON; a body with both claude names is refused (A2 HP3) | the probe 3.5 items 7 and 8; the refresh behaviour (UNVERIFIED, A2 2.3) |
| **CN5** | GitHub device flow in the Bridge against a fake GitHub | the interval is honoured (a fake clock), `slow_down` adds 5 seconds, `expired_token`, `access_denied` and a timeout end in distinct words, the token is stored once, 0600 and never in a response; the link shown is always `verification_uri` of the configuration, not of the response; `console.github_client_id` is the only new setting and is not a secret | a registered OAuth app and the vendor's enablement of the device flow (the maintainer's, once); the scopes page returned 404, so the scope list is UNVERIFIED until the reviewer reads it; **DESIGN-QUESTION 2 answered by the maintainer as (b) or (c)** (CN5 does not ship under (a)), and DESIGN-QUESTION 3 for its routes |
| **CN6** | the OpenCode provider rows and **Add a provider** | a missing reference shows `key missing`; **Add a provider** makes two requests and a failed second one leaves the card saying "key stored, not yet used"; the key is in no URL, log or response | none |
| **CN7** | Reconnect, Disconnect, the stale count, GitHub's expiring-token refresh | a reconnect raises the version once and the stale count equals the workspaces with an older version; a refresh an hour before expiry in a fake clock; a refused refresh turns the row to `expired` | the refresh grant's request shape is read from the vendor's page when built |

**As built (CN6, task #1626; D107).** `internal/dashboard/providers.go` reads the profile's OpenCode body (references only) and the secrets' metadata into one row per provider with the states `key set`, `key missing`, `refused` (a reserved login secret) and `no key`; the card `pf-providers` follows the Connections card on the page of one profile. **D107 (maintainer, on #1626): the card has a script of its own**, `dashboard-connections.js`, loaded only on the page of one profile, with a cap of **4 KiB** (`maxConnectionsBytes`) that is outside the D94 sum of 40 KiB (which does not change). **Set the key** points the existing secret form at the name; **Add a provider** POSTs `/profiles/{p}/secrets/{<id>_key}` and then `/profiles/{p}/opencode` with the version of the first answer, the key in the first request's body only; a failed second request says "Key stored, not yet used by the body". The vendor key pages are static text of the page (UNVERIFIED addresses, never fetched, not links).

**As built (CN2, task #1624).** `internal/workspace/docker/connect.go`, `connect_body.go`, `connect_reader.go`, tested against a small fake Engine API over a Unix socket; no route calls it (CN3). The helper's container is `cirak-cn-<26 base32>` with the label `cirak.connect=1`, no mount field at all, `LogConfig` `none`, `AutoRemove`, `no-new-privileges`, all capabilities dropped, a read-only root, two size-bounded tmpfs (`/home/cn`, `/home/cn/cfg`), 64 pids, 256 MiB, and `sleep infinity` as its own process; the engine's allowlist gains exactly start, stop, inspect, remove and exec for that name shape (no kill, logs, attach, archive or update). The exec has `Tty: true` (`Engine.StartExecTTY`; `StartExec` still sends `"Tty":false`), the nine-variable environment of 3.2 (with `BROWSER=/bin/true`) and the fixed argv `sh -c 'stty -echo cols 200; exec claude setup-token'` (the exec API pinned at v1.41 had no console size, so `stty` sets it; v1.44, pinned since task #1755, has the exec `ConsoleSize` of v1.42, which CN2 does not send: UNVERIFIED on the real daemon). The closed reader keeps 64 KiB, drops lines over 4 096 bytes, strips terminal sequences, and recognises a link (the whole line, `https://` and a listed suffix, lower-cased before the compare), the code prompt (also as an unfinished last line) and the token; the prompt text and the token prefix are **injected** and an empty one never matches. **Readings the maintainer may change:** the idle timeout of 120 s starts at the code prompt and restarts when the code is sent (the CLI does not tell the Bridge when the browser approved); an upper-case host is lower-cased and accepted (`CLAUDE.AI`); a link must be a line of its own. `Connector` is single-flight (`connect_busy` with the seconds left), ends at the wall clock (default 10 minutes) with `timeout`, removes its container on every outcome on a context of its own, and `Sweep` removes every `cirak.connect=1` container. The token goes to the injected `OnToken` as a `[]byte` that the reader and the connector zero; the store write is CN3.

## 10. Wireframes

At **1 440 px** (the profile page, two columns: the card on the left, the card's help text on the right):

```
+------------------------------------------------------------------------------------------------------+
| Profile: default                                              [ Edit ]  version 14                   |
+------------------------------------------------------------------------------------------------------+
| Connections                                                                                          |
|                                                                                                      |
| Claude         connected, until 2027-12-21 (one year from connecting, assumed)   [Reconnect][Disconnect]|
|                Lets the workspaces' Claude Code run on your plan.        [Connect with a full account login]|
| ---------------------------------------------------------------------------------------------------- |
| GitHub         expiring in 6 days (2026-12-29)                           [Reconnect][Disconnect]      |
|                Class: all my repositories. Wider than one token per repository.                      |
| ---------------------------------------------------------------------------------------------------- |
| OpenCode       anthropic  key set      9f3a21c0  set 2026-12-10  no expiry          [Replace key]    |
|                openai     key missing  (the body refers to openai_key)               [Set the key]    |
|                [ Add a provider ]                                                                    |
+------------------------------------------------------------------------------------------------------+
| Claude is connecting ...   Open this link, approve, then come back:    [ Copy ] [ Open ]             |
|   https://claude.ai/...    The CLI asks for a code:  [______________________] [ Send ]   [ Cancel ]   |
|   Time left 9:12. Nothing is saved until it finishes.                                                |
+------------------------------------------------------------------------------------------------------+
| Secrets (write-only) ...   Workspaces ...                                                            |
+------------------------------------------------------------------------------------------------------+
```

At **390 px** (one column, each row a block, buttons full width and at least 44 px high, the code large):

```
+--------------------------------------+
| Profile: default      version 14     |
+--------------------------------------+
| Connections                          |
|                                      |
| Claude                               |
| connected until 2027-12-21           |
| (assumed: one year)                  |
| [ Reconnect ]                        |
| [ Disconnect ]                       |
| [ Connect with a full account login ]|
+--------------------------------------+
| GitHub                               |
| EXPIRING in 6 days                   |
| Class: all my repositories           |
| [ Reconnect ]  [ Disconnect ]        |
+--------------------------------------+
| GitHub is connecting                 |
| Open github.com/login/device and     |
| enter exactly this code:             |
|          ABCD-1234                   |
| [ Open ]  [ Copy ]  [ Cancel ]       |
| Only if you pressed Connect just now |
| Time left 12:40                      |
+--------------------------------------+
| OpenCode                             |
| anthropic   key set  9f3a21c0        |
| openai      KEY MISSING [Set the key]|
| [ Add a provider ]                   |
+--------------------------------------+
```

Both are text: the state is in words (not colour alone), every button is a real `<button>` with a label, the live region of the card announces state changes, and the code and the link are selectable text.

## 11. DESIGN-QUESTIONs

1. **Where does the Claude helper run, and is there a host-mode helper?** The options: **(a)** a throwaway container on the rootless daemon (3.2), so Connect Claude exists only in container mode; **(b)** also a host child of the Bridge under a temporary `HOME` in host mode, so the token and the code live in a process of the Bridge's own uid. **Recommendation: (a).** **Answered (D100): (a).** (b) puts the secret in the same uid as the harnesses the same-user rule exists to keep out, and gains a button only in the deployment that is being retired (D89).
2. **Is the device-flow GitHub token offered at all, given that D79 chose the fine-grained token and least privilege?** The options: **(a)** do not build it; **(b)** build it as an **additional, labelled class** beside D79's token, never the default, per profile, with the table's row 4.2 on the card; **(c)** make it the default. **Recommendation: (b).** **Answered (D100): (b).** It is what the maintainer wants for his own repositories ("workers reach his repositories with his own account"), it removes the paste, and it leaves D79 intact for every template that runs foreign code; (c) would change D79, which only the maintainer can do and this record does not. **A note for the decision (written before D100, kept as history):** the matrix of section 7 then kept every GitHub Connect absent; D100 item 4 changed the rule, so under (b) GitHub Connect is enabled once CN5 exists, where the secret form is allowed.
3. **Do the connect routes share `console.profiles_socket`, or is there a fifth write socket?** D92 item 5 says one socket per write surface. **(a)** the same socket (a connect writes only the profile's own secrets, the same surface as the secret form, one more template group in the gate); **(b)** a fifth socket `console.connect_socket`. **Recommendation: (a).** **Answered (D100): (a).** The surface is the same, the same-user rule is the same, and a fifth socket adds a configuration key and a listener for no new reach; the ADR-031 amendment adds the four route templates.

## 12. Facts and their sources

Read-only fetch on 2026-12-23, output treated as data (a subagent; the CLI reference page was truncated, the rows quoted are from its verbatim text):

- **Claude Code:** https://code.claude.com/docs/en/authentication (the one-year token, the plan requirement, the two limits, the Linux credential file and `CLAUDE_CONFIG_DIR`, the browser-or-code login) and https://code.claude.com/docs/en/cli-reference (`claude setup-token`, `claude auth login` with `--email`, `--sso`, `--console`, `claude auth status` with `--text`, its JSON keys `configDirectory`, `authMethod`, `loginExpiresAt`, exit codes).
- **GitHub:** https://docs.github.com/en/apps/oauth-apps/building-oauth-apps/authorizing-oauth-apps (the device flow, its endpoints, fields and errors, the expiring tokens and the 2027-01-05 change); https://cli.github.com/manual/gh_auth_login, `gh_auth_status`, `gh_help_environment` (browser flow, `--with-token` minimum scopes, `--scopes`, expiring credentials by default, `GH_TOKEN`, `GH_CONFIG_DIR`);
  https://docs.github.com/en/authentication/keeping-your-account-and-data-secure/managing-your-personal-access-tokens (fine-grained limits, repository selection, organisation approval, expiry). **The scopes page**
  (`.../scopes-for-oauth-apps`) **returned 404** when this record was written: the meaning of `repo`, `read:org` and `gist` was not verified then. **Read again on 2026-12-24 (CN5, a subagent, output treated as data): HTTP 200**, quoted in section 14.
- **OpenCode:** https://opencode.ai/docs/providers/ and https://opencode.ai/docs/config/ (`/connect`, `{env:...}`, `{file:...}`, the global configuration path). **NOT STATED:** `opencode auth login` and where its credentials are stored.
- **Repository facts** (`main` `c775cf4`): `internal/profiles/store.go` (`PutSecret`, `maxExpiryYear`); `internal/workspace/docker/profile.go` (`claudeTokenName`, `claudeCredsName`); `cmd/cirak/profilessocket.go` (`ownerGate`); `cmd/cirak/opencodeuser.go` (`extensionsOwnerGate`); `cmd/cirak/workersocket.go` (`workersUIDGate`, `prodWorkerUIDs`); `internal/console/write.go` (the gate's templates); `internal/adapters/claudecode/state.go` (the `api_key_source` check); A2 sections 2.1 to 2.4, 5, 10 to 15.
- **UNVERIFIED, all of them:** the prompts, prefix and length of the CLI outputs (3.1); that `BROWSER` is honoured; the pty exec on the real daemon; the egress list and the vendors' hosts; the scopes' reach; GitHub's refresh request shape; how an OpenCode login is stored.

## 13. Consequences and limitations

- **Docs only.** Nothing here changes a default, a key, a D-item or a workflow; the existing paste forms stay (every Connect has the paste path as its fallback, and in a deployment where Connect is absent the paste form is the whole of it).
- **A larger console, again.** One more write group on the profiles socket (DESIGN-QUESTION 3) and one outbound HTTPS client in the Bridge (GitHub), each with its audit and its bounds.
- **The credential problem is still bounded, not solved**: a credential in a workspace is readable by the code that runs there (A2 section 6); Connect removes the typing and the paste, not the exposure. The device-flow GitHub token **widens** it (4.2) and that is why it is a question for the maintainer.
- **The probe decides the Claude half.** Until the maintainer runs 3.5 once, CN3 and CN4 do not ship and the Claude row stays the paste form.
- **A needed change to `docs/deploy/CONSOLE.md`** (the route templates, `console.github_client_id`, the helper's requirements) and to ADR-031's amendment line was **prepared, not made here**; CN1 made the ADR-031 record, **CN5 made the GitHub part of `CONSOLE.md`** (section 14); the Claude part (the helper's requirements) waits for CN2 to CN4.

## 14. As built: CN5 (task #1625): GitHub with a device code

Built: `internal/githubflow` (the Bridge's own HTTPS client of the device flow), the two gate templates `POST /profiles/{name}/connect/github` and `.../cancel` (ADR-031, CN5 amendment), their handler on the profiles socket (`cmd/cirak/profilessocket.go`), the GitHub row's controls on the card, the key `console.github_client_id` (`CIRAK_CONSOLE_GITHUB_CLIENT_ID`, public, not a secret), and the guide "Connect GitHub with a device code" in `docs/deploy/CONSOLE.md`. Everything was tested against a fake GitHub (an `httptest` server) and a clock that does not wait: **no request went to GitHub**, and no OAuth app exists yet (the maintainer registers it once).

**What the vendor's pages said, read again on 2026-12-24 (a read-only fetch; the part of the first page about refresh was cut off, so it is not relied on):** the device flow is `POST https://github.com/login/device/code` with `client_id` and an optional space-delimited `scope`, answering `device_code` (40 characters), `user_code` (8 characters with a hyphen), `verification_uri`, `expires_in` (default 900) and `interval` (minimum seconds between polls); the poll is `POST https://github.com/login/oauth/access_token` with `client_id`, `device_code` and `grant_type=urn:ietf:params:oauth:grant-type:device_code`; "The `client_secret` is not needed for the device flow"; the answer is form-encoded unless `Accept: application/json` is sent; the errors are `authorization_pending`, `slow_down` ("5 seconds are added to the minimum interval"), `expired_token`, `unsupported_grant_type`, `incorrect_client_credentials`, `incorrect_device_code`, `access_denied` and `device_flow_disabled`; the rate limit is "50 submissions in an hour per application". **The scopes page answered:** `repo` "Grants full access to public and private repositories including read and write access to code, commit statuses, repository invitations, collaborators, deployment statuses, and repository webhooks", `read:org` is "Read-only access to organization membership, organization projects, and team membership", `gist` "Grants write access to gists", `workflow` "Grants the ability to add and update GitHub Actions workflow files", and scopes "do not grant any additional permission beyond that which the user already has". **So `repo` is confirmed and no DESIGN-QUESTION is needed for it.** The fetch also reported "Starting January 5, 2027, newly registered GitHub Apps and OAuth apps on GitHub.com will only support expiring user access tokens" (eight hours; a refresh token of six months without use).

**Not stated by those pages** (so decided here and tested): whether the device-code request needs the `Accept` header (the Bridge sends `Accept: application/json` on both calls); the HTTP status of each error (the Bridge reads the JSON `error` field of any 2xx answer and treats a non-2xx, an oversize or an unreadable answer as a failed call; three in a row end the flow as `unreachable`); whether `scope` is required in the first request (the Bridge always sends `repo`).

**Decisions inside the slice (none changes a D-item):** the link shown is the configured `https://github.com/login/device`, never the answer's `verification_uri`; the answer's `user_code` must be 4 + 4 upper-case letters or digits with a hyphen, else the whole answer is refused; the interval is the answer's, at least 5 and at most 120 seconds, `slow_down` adds 5 (or takes the larger interval GitHub names); the flow's own deadline is the answer's `expires_in` (900 if absent, at most 1800) and ends as `timed_out`, apart from GitHub's `expired_token` (`code_expired`); a token that comes with an `expires_in`, a `refresh_token` or a `refresh_token_expires_in` **key, in any form** (a number, a string, zero, null, empty: the key is what counts, FIX-CN5) is **not stored** (`expiring_token`: nothing refreshes it before CN7, and a token that dies in eight hours without a word is worse than no token); a token whose granted scope lacks `repo` is not stored (`scope_missing`); the token is written with the same store call as a pasted one (`github_token`, set, or replaced when held), after asking the same-user rule **again** at the write, and never has an expiry; one flow at a time in the whole Bridge (`connect_busy`), shared by the dashboard's source and the socket (one manager per store and client id); the account's login name (`GET /user`, threat 8) and the 60-second hold are **not built** in CN5 (stated again in Limitations and in the threat 8 row): a reconnect replaces the secret at once, and the row says so before the press when a token is held.

**The card:** the GitHub row always says "All my repositories ... Least privilege: no ... stays the default"; the Connect button is drawn (hidden, shown by the script) only when the Bridge says `enabled` **and** the page loads its script; a new word `no_client_id` (after the gates) says the client id is not set; while a flow runs the row shows the code, the configured link, the lure sentence of 4.1, the time left in words and a Cancel; the page reloads every five seconds until the flow ends (no read route is needed, so the `GET` stays refused); each ending has a sentence of its own on the profile it happened to. The page script grew by 615 bytes and the sum of the page scripts is **40 926 of 40 960**: a further script feature needs the cap decision again.

**Limitations:** the account's name and the 60-second hold of threat 8 are **not built in CN5** (a reconnect replaces a held token at once; the row says so before the press); the code and the link are drawn **only for the operator who pressed Connect, and only on a request that came through the dashboard's Unix socket** (FIX-CN5-2, review #1722 P2-1: `OpenWithOptions` (which `Open` calls) builds the handler with `CodeToStarter` from the transport, `internal/dashboard/server.go`, and ignores the caller's value, so the dashboard's own TCP listener `CIRAK_DASHBOARD_ADDR` never draws a code, whatever header a caller sends; on the socket the page compares the flow's starter with `X-Cirak-Operator`, which the console gate rebuilds from the signed-in identity, `internal/console/gate.go:291`, and the socket's directory is the Bridge user's, mode exactly 0700, `internal/dashboard/listen_linux.go:48`, with one listener per dashboard, `server.go` "set only one"). So the starter check is as strong as the console gate plus the Bridge user's own access to that socket: anyone who can open the socket as the Bridge user can send any name; that is the same trust as the rest of the console. Another reader sees "a connection is in progress, started by another operator", a flow or a reader whose name is not known sees no code), and any operator who can read the page can still press Cancel once a code exists; the Bridge's HTTP client is Go's default, so it honours `HTTPS_PROXY` and `NO_PROXY` of the Bridge's environment (TLS stays end to end and redirects are refused); the token is a Go string held from GitHub's answer to the store write and is not zeroed (the response buffer, the parsed answer and one variable hold it until the garbage collector frees them); a Cancel that lands after the answer and before the write wins, and one that lands during the write is answered `connect_not_waiting` (too late) while the token is stored; the flow is not run against GitHub (no OAuth app, no network here); the 15-minute code and the interval are the vendor's words, read, not observed; the reload shows a new code only after a Connect press; a Bridge restart forgets a running flow (the code simply expires at GitHub); a read-only process that has the socket configured says `enabled` on the card (section 7's limit) and the POST then answers `502` from the gate.
