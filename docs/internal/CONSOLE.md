# Remote operator console (ADR-031): operator runbook

> The person who sets the console up reads the guide, [docs/deploy/CONSOLE.md](../deploy/CONSOLE.md). This is the operator's reference it was before; it moved here unchanged.

This page is for the operator who puts the Cirak dashboard, the session timeline and "Open in VS Code" behind a sign-in on a
private host. It follows ADR-031 (accepted, D44). **Everything under "Prepared change" is a change a person with access to the
proxy host prepares and applies: Cirak's repository, its tests and its workers make no host, proxy or DNS change and contact
none.** Nothing here was run against a live host by the author; every claim about a product's behaviour carries its source or
is marked UNVERIFIED.

## What runs where

| Piece | Where | What it does |
| --- | --- | --- |
| The dashboard | the Bridge process, a `0700` Unix socket | read-only pages and JSON (ADR-023): sessions, executions, audit, the session timeline (S3, S4) |
| `cirak console serve` (the gate) | a separate process of the same binary, a private address with TLS | `GET`/`HEAD` only; checks Host and Origin, a shared secret header and one identity pair; then proxies to the socket |
| oauth2-proxy and Traefik | the proxy host (not Cirak) | GitHub sign-in with MFA, forward-auth, the two routers `console` and `code` |
| code-server | a `cirak` user service on a private address | the editor and terminal the "Open in VS Code" link opens |

The gate, the Bridge and code-server run as the same `cirak` user, so the real boundary is forward-auth plus the gate secret
plus code-server's own password, not the process split.

**Precondition outside Cirak (D43):** the maintainer's GitHub account has **MFA** enabled. It is a GitHub account setting;
Cirak cannot check or enforce it, and the sign-in is the only door to the forward-auth session.

## Configuration keys

Every key is a `console.*` setting with a `CIRAK_CONSOLE_*` environment name (the effective configuration of ADR-027); secrets
are file references only, never a value in the file, the environment or argv.

| Key | Environment | Meaning |
| --- | --- | --- |
| `console.listen` | `CIRAK_CONSOLE_LISTEN` | the gate's private address and port (loopback or an explicit private IP literal; no wildcard, public address or name) |
| `console.tls_cert`, `console.tls_key` | `CIRAK_CONSOLE_TLS_CERT`, `CIRAK_CONSOLE_TLS_KEY` | the gate's certificate and key; it refuses to start without both |
| `console.socket` | `CIRAK_CONSOLE_SOCKET` | the dashboard's Unix socket the gate proxies to |
| `console.projects_socket` | `CIRAK_CONSOLE_PROJECTS_SOCKET` | optional (ADR-033 S5): the Bridge's dedicated projects socket (`0700` directory, `0600` socket). Set in the gate **and** in the Bridge it turns on the two `POST` templates `/projects` and `/projects/{name}/onboard`; unset, the gate stays read-only. Never the same path as `console.socket` |
| `console.extensions_socket` | `CIRAK_CONSOLE_EXTENSIONS_SOCKET` | optional (D85 item 4): the Bridge's dedicated worker-extension approval socket (`0700` directory, `0600` socket). Set in the gate **and** in the Bridge it turns on the third `POST` template `/workers/{name}/extensions/approve` (approve the observed plugin and MCP names of one worker from the console, the same atomic store as `cirak claude extensions approve`); unset, the page at `/workers/{name}/extensions` is read-only. Never the same path as `console.socket` or `console.projects_socket`. A process started read-only opens no socket. **Same-uid rule (ADR-040 3.1, fail closed):** `cirak config check` REFUSES this key, the Bridge does not open the socket, and the page offers no approve control while the OpenCode server (`harness.opencode.url`) runs as the Bridge's own uid or who runs it cannot be determined; run the OpenCode server as a separate user (`docs/deploy/OPENCODE-SEPARATE-USER.md`) or approve with `cirak claude extensions approve`. **Where it may live:** any absolute path in its own `0700` directory; with `harness.claude.mode: single_user` that directory is added to every Claude worker run's deny paths (as the admin socket's is), so workers cannot reach the socket, and an `acl.roots` entry that holds it is refused. |
| `console.workers_socket` | `CIRAK_CONSOLE_WORKERS_SOCKET` | optional (D91, task #1448): the Bridge's dedicated add-worker socket (`0700` directory, `0600` socket). Set in the gate **and** in the Bridge it turns on the fourth `POST` template `/workers/add` (add a Claude worker from the console: the same flow as `cirak worker add`, then a restart through the restart path and a health check; see "Add a worker from the console" below). **Refused when the OpenCode server runs as the same user as the Bridge, or when who runs it cannot be determined** (`cirak config check` says so); never the same path as another socket |
| `console.profiles_socket` | `CIRAK_CONSOLE_PROFILES_SOCKET` | optional (ADR-038 A2 HP1): the Bridge's dedicated harness profile socket (`0700` directory, `0600` socket); needs `workspace.state_dir` (the store is `<state_dir>/profiles`). Set in the gate **and** in the Bridge it turns on the `POST` templates `/profiles/{name}`, `/profiles/{name}/secrets/{secret}` and `/profiles/{name}/opencode` (HP4: set or clear the profile's OpenCode body, **references to secrets only**, never a key) and the pages `/profiles` and `/profiles/{name}`; a secret is **write-only** (set, replace, delete; never shown again: only a fingerprint, the set-at time and the expiry). Absolute, clean, and none of the other four sockets. Refused (the socket is not opened, `cirak config check` and `cirak doctor` say `REFUSED`) while the OpenCode server runs as the Bridge's own user, as for `console.extensions_socket`. **The proxy in front of the gate sees the request body of a secret change: it must not log request bodies.** |
| `console.workspaces_socket` | `CIRAK_CONSOLE_WORKSPACES_SOCKET` | optional (ADR-038 A6 TF1c): the Bridge's dedicated workspace socket (`0700` directory, `0600` socket); needs `workspace.provider docker`. Set in the gate **and** in the Bridge it turns on the three `POST` templates `/workspaces/{id}/start` and `/workspaces/{id}/stop` (start or stop one workspace; the body is exactly `{}`); there is **no create, no delete and no wake** template. The one removal act is `POST /workspaces/{id}/remove` (WS-DELETE-2, ADR-038 A14 sections 7b and 7c; body exactly `{"confirm":"<the workspace ID>"}`, D145, the one template whose body is not `{}`; the workspace page asks for its ID typed first; the Bridge exports, archives and deletes, as `cirak workspace delete` does). A start counts against `workspace_start_per_hour` and must pass its health check; a stop of a workspace that has a run, a guard or a person using it is refused (`workspace_busy`). **Refused when the OpenCode server runs as the same user as the Bridge, or when who runs it cannot be determined** (`cirak config check` and `cirak doctor` say so; the socket is not opened); never the same path as another socket. **The proxy in front of the gate must not log request bodies** (as for every write socket). The pages `/workspaces` and `/workspaces/{id}` are read-only and do not need the socket. The third, `/workspaces/{id}/clear-cache` (WS-CLEAN-2, ADR-038 A12 section 4), is the Clear downloads button of a stopped workspace. |
| `console.github_client_id` | `CIRAK_CONSOLE_GITHUB_CLIENT_ID` | optional (ADR-038 A4 CN5): the **client id** of the OAuth app you register at GitHub for the "Connect GitHub" button of a profile page (8 to 64 of letters, digits, `.`, `_` and `-`). It is **public, not a secret** (GitHub shows it on the app page, and the device flow needs no client secret). Read by the Bridge, not by the gate. Unset, the GitHub row says `no_client_id` and draws no button; the pasted fine-grained token of ADR-038 A2 stays the default. See "Connect GitHub with a device code" below |
| `console.hosts` | `CIRAK_CONSOLE_HOSTS` | the Host names the gate answers to (lower-case DNS names; none by default) |
| `console.gate_secret_file` | `CIRAK_CONSOLE_GATE_SECRET_FILE` | a `0600` file of at least 32 random bytes, owned by the service user, read once at start; the proxy sends its content in `X-Cirak-Console-Gate` |
| `console.allowed_identities` | `CIRAK_CONSOLE_ALLOWED_IDENTITIES` | a JSON array with exactly one `{"user", "email"}` entry: the GitHub login and the verified email, both must match `X-Auth-Request-User` and `X-Auth-Request-Email` |
| `console.login` | `CIRAK_CONSOLE_LOGIN` | optional (LOGIN-L1, ADR-031 A4, rc.24): `proxy` (the default: the forward-auth path alone, as before) `both` (that path and one OIDC provider) or, from LOGIN-L2, `oidc` (the provider alone: the forward-auth path stops being a way in **only while the provider is on and a person has passed a test at it**; `cirak console login reset` makes it the way in again). `both` and `oidc` need `console.login_state_file` |
| `console.login_state_file` | `CIRAK_CONSOLE_LOGIN_STATE_FILE` | required with `both` or `oidc` (LOGIN-L2): an absolute path of a `0600` file the service user writes: the provider's state (`draft`, `tested`, `on`) for exactly its current settings, the last passed test and the reset's mark. No secret is in it |
| `console.login_allow_private_issuer` | `CIRAK_CONSOLE_LOGIN_ALLOW_PRIVATE_ISSUER` | optional, default false (FIX-2269): lets a provider named in `console.login_providers` sit at a loopback, private or unique-local address; never link-local, and never for a provider typed on the Sign-in page. A provider the console will not call is `provider_address` in the journal, on the page and in `config check`. |
| `console.login_settings_file` | `CIRAK_CONSOLE_LOGIN_SETTINGS_FILE` | optional (LOGIN-L2b-3, D161, ADR-031 A4 section 13): an absolute path of the file the console writes the provider's settings to (the issuer, the client ID, the identity and a random id of the secret; **the client secret is in `<this path>.secret`, a file of its own, 0600, write-only**). It is the other source than `console.login_providers`: **never both** (the console and `cirak config check` refuse it, naming both keys). With `console.login=both` and no file yet the Sign-in page offers the form (the first setup); saving needs the one-time shell code, makes the provider draft, and **needs a restart of the console** to be read. The directory chain is held to the state file's rule. Unset: the settings are `console.login_providers`'. |
| `console.login_socket` | `CIRAK_CONSOLE_LOGIN_SOCKET` | optional (LOGIN-L2b-2, D161, ADR-031 A4 section 11): an absolute path of the Bridge's own socket for the console login's four `POST` templates (`/login/test`, `/login/on`, `/login/off`, `/login/link`). It needs `console.login_state_file` (the writes are to that file) and must be none of the other sockets. The Bridge and the console must run as the **same user** (the state file is that user's); the Bridge does not open it otherwise. Unset: the console cannot write the login state, and the shell commands are the only way |
| `console.login_providers` | `CIRAK_CONSOLE_LOGIN_PROVIDERS` | optional, used when `console.login=both`: a JSON array of exactly one `{"issuer", "client_id", "client_secret_file", "identities": [{"sub", "name"}]}` object. The issuer is an `https` URL (no trailing slash, query or user); `client_secret_file` is a `0600` file like the gate secret (8 to 512 printable bytes, never the secret itself in the configuration); `identities` are 1 to 4 provider subjects (`sub`, never an e-mail) and an optional display name |
| `console.code_url` | `CIRAK_CONSOLE_CODE_URL` | the code-server address of the deep link: `https://<host>` only (no userinfo, port, path, query or fragment) |
| `console.code_hosts` | `CIRAK_CONSOLE_CODE_HOSTS` | the hosts the deep link may use (lower-case DNS names); the host of `console.code_url` must be byte-equal to one of them |
| `console.agent_workspaces` | `CIRAK_CONSOLE_AGENT_WORKSPACES` | optional, D78: a JSON array of `{"path","label","project","harness"}` naming the directories that are the home of an agent (for example `/opt/cirak/workspace/workers/a`, `/b`, `/c`). Sessions whose directory is **exactly** one of them are shown in an "Agents" section (Overview and Sessions), not under Repositories. `path` is absolute, clean and under a lifecycle root; `label` is 1 to 40 printable characters; `project` and `harness` (`opencode` or `claudecode`, a hint) are optional; at most 16 entries, no duplicate path. An invalid list is a start error and a `cirak config check` refusal; unset changes nothing. |

`console.code_url` and `console.code_hosts` are set together or not at all. `cirak config check` and `cirak doctor` refuse an
invalid pair (an `http` URL, a host outside the list, an upper-case host, a trailing dot, a wildcard); so does the Bridge at
start. Without them the session page shows neither the link nor the terminal commands.

Rotation of the gate secret is a replacement of its file followed by a restart of the gate.

## Login through an OIDC provider (LOGIN-L1, ADR-031 A4, rc.24)

Off unless `console.login=both`. The gate then speaks to **one** OpenID Connect provider itself (Keycloak first): an authorization-code flow with PKCE `S256`, an exact redirect URI,
`state` bound to your browser (the login in flight is a sealed cookie of the browser's own; the gate keeps nothing per start, so no number of starts can push your login out), `nonce`, a signed ID token checked against the provider's keys (RS256 or ES256 only), and the person is known by the provider's `(issuer, sub)`, which must
be in `console.login_providers`. **Signing in gives no right of its own: a provider that authenticates a stranger lets nobody in.** The forward-auth path (GitHub behind oauth2-proxy)
stays and is the way back in if the provider is broken. **No flood of requests can stop a request that carries the proxy secret or a valid session** (D148): the gate checks the proxy secret first, in constant time, and a request that carries it (or a valid session) is never refused by a failure count and none of its refusals is counted. Behind one proxy every browser is one TCP peer for the gate, so the failure budget (ten refusals a minute, then 429 for a minute) slows **only requests that brought neither**: anonymous requests, a forged or old session cookie, a guessed secret. The login routes count into nothing. What a flood can still do is make a **new** login say "try again" for a moment (the calls to the provider are bounded, four at once), and slow other requests that carry no proof.

- **Register** in the provider a confidential client with the redirect URI **exactly** `https://<first host of console.hosts>/login/oidc/callback` (no port: the console must be reached on 443 for this slice), the standard flow only, PKCE `S256`, and read its `sub` for your user once (the id of the user in the provider, not the e-mail).
- **Routes** (GET only, on the first console host only): `/login/oidc/start` begins, `/login/oidc/callback` is the provider's return, `/login/oidc/logout` ends the session (the page then says in one sentence that **the provider's own session stays open**, so signing in again may ask for no password: D165, the console does not call the provider's `end_session_endpoint`). The gate keeps the session in memory for eight hours (at most 16): a restart or a logout signs you out (a restart also ends a login that was in flight).
- **Deployment (yours):** the `/login/oidc/*` paths and the requests that carry the gate's session cookie must reach the gate **without** a forward-auth rejection in front (forwardAuth refuses a request before the gate sees it): a second console host without forwardAuth, or a path exemption, as you decide. Prefer the narrow form (an exemption of `/login/oidc/*` and of requests with the session cookie): on a whole second host without forwardAuth every anonymous request on the internet reaches the gate. That is safe for the forward-auth path (the proxy's requests carry the secret and are never slowed by anyone else's refusals, D148), but the anonymous requests are refused and counted as for any peer that brings no proof. The code-server hosts stay on the forward-auth path in this slice.
- **What you see:** every login, refusal and request proven by the login is a `console_access` line with `via=oidc` and a closed reason (`state`, `provider_error`, `provider_down`, `token_exchange`, `id_token`, `identity`); the provider's own text, tokens and the code are never written. **The page that answers a refused return from the provider says the same closed word with a plain sentence** (for example `Reason: id_token`, and what to check), as fixed text: nothing of the token, of the person or of the provider's own answer is in it. A provider that is down, slow or lacks `S256` answers `503` and the page shows nothing from it.
- **The states (LOGIN-L2, ADR-031 A4 section 10).** The provider is `draft` (nobody can sign in), `tested` or `on`; people sign in only while it is **on**, and any change of its settings (issuer, client, secret file, identities) makes it `draft` again. Everything is done from a shell as the service user, which is the second factor (D144): `cirak console login test` prints a one-time link (ten minutes) that opens `/login/oidc/test`; sign in there as one of the identities, and the gate records the passed test and makes no session; `cirak console login on` turns the provider on (it needs that test, at most ten minutes old); `off` turns it off and is **refused** when it would leave no way in; `status` says where it stands. With `console.login=oidc` the forward-auth path is closed only while the provider is on and a tested identity exists, and a state file that cannot be read keeps it open.
- **The way back in: `cirak console login reset`** (a shell, the service user; no restart): `console.login` is read as `proxy`, the provider is `draft`, every session of the gate's login ends at once, the identities are kept. A new `on` after a new test ends the mark. `cirak config check` and the gate's start refuse `console.login=oidc` that would leave no way in.
- **Audit and upgrade (FIX-2197).** `test`, `on`, `off` and `reset` each write one line to `<console.login_state_file>.audit` (who by uid, which action, done or refused and a closed reason; never the ticket). Run them as the service user, never as root. **Upgrading from rc.24 with `console.login=both`:** set `console.login_state_file` (an absolute path in a directory the service user owns) in the same step, or the console gate and `cirak config check` refuse; the provider then starts as `draft` (test it and turn it on); the forward-auth path stays open in `both`. The link `cirak console login test` prints carries its ticket in the URL: keep your reverse proxy's access log private (it is good once, for ten minutes).
- **From the console (LOGIN-L2b-2, D161).** With `console.login_socket` set, the console's gate has six write templates (**test**, **on**, **off**, **link**, **link/confirm** and **unlink/{id}**; each audit line is `login_<action>`): **test** (starts a test; the answer is a one-time ticket the page opens as `/login/oidc/test?ticket=...`), **off**, **on** and **link**. `on` and `link` need a **one-time code from a shell**: run `cirak console login code` as the service user and type the code on the page (it works once, for ten minutes, for one change; only its hash is kept). That is the second factor from the GitHub (proxy) path, which proves no fresh login. From a session of the gate's own login `on` and `link` are refused (`stepup`) until the step-up exists. **The console never turns the last way in off** (`login_last_way_in`), and `cirak console login reset` works whatever the page did. A **link** is a fresh login at the provider (`prompt=login`, `max_age=0`, and the gate checks `auth_time`) in the browser that asked for it (the link ticket is useless without that browser's cookie, so a ticket in a proxy log links nobody), and the subject is only **pending** until the same person confirms it on the console in that browser (ten minutes); then it is added to the provider's identities (at most four with the configured ones), the provider is `draft` again and needs a new test. It is refused under `console.login=oidc`, and an impossible link is refused before the shell code is spent. `cirak console login status` lists the linked identities as hashes; the audit line has the same hash. The page itself and the provider's own settings from the console are later slices (L2b-3).
- **Good to know about links and fingerprints (NITS-26).** A fingerprint is twelve hex digits (48 bits) of a hash of the issuer and the subject, **not salted**: someone who suspects that a subject is a number or a short name can check a guess against it, so it is shown to operators only. The shell code of `link` is spent when the link **starts**, before the provider is reached: if the provider is down, you give up the login, or eight links are pending, ask for a new code. A pending link lives in the gate's memory, so a console restart drops it (nothing is linked; start again). Start a link from the console's **login host** (the first of `console.hosts`); from another host it cannot finish and the code is spent for nothing. **Unlinking one puts the provider back to `draft` for everybody**: every sign-in made through it ends at once, and it needs a new test and a new code.
- **The Sign-in page (LOGIN-L2b-page).** `https://<console host>/signin` (the **Sign-in** item of the menu, there when the login is configured or the socket is set) says in words where the sign-in stands, offers the one next step as one button (test, turn on, turn off), lists the linked sign-ins as short fingerprints with an **Unlink** button each, and has **Link another sign-in** and **Confirm the link**. Turning on and linking ask for the code of `cirak console login code`, and the page prints that command and why. If a key is missing it names it (`console.login`, `console.login_providers`, `console.login_state_file`, `console.hosts`; and `console.login_socket` for the buttons). It works on a phone. It does not edit the provider: the settings are the keys above.
- **The provider's settings from the console (LOGIN-L2b-3).** With `console.login_settings_file` set (and `console.login_providers` not), the Sign-in page has a **form for the issuer, the client ID, the client secret and your subject at the provider**, and saving needs the one-time code of `cirak console login code`. The secret is written once, to `<console.login_settings_file>.secret`, and is never shown again; leave it empty later to keep it. The provider is **draft after every save** (test it again, then turn it on), and **the console must be restarted** to read the new settings (until then it keeps the old ones and the provider is draft). The issuer must be `https` with a **public** address: a private, loopback or link-local address (or a name that resolves to one) is refused at the write and at every connection, and no redirect is followed. **Moving from `console.login_providers`:** remove it from the config, restart, then enter the settings on the page (the secret is entered again; the old client secret file is not read any more). Both set is refused at the start and by `cirak config check`.
- **A step-by-step guide for Keycloak** (what to set at Keycloak and on the Sign-in page, what you see after each step, what to do when it fails; **not rehearsed on a real Keycloak**, and said so): [LOGIN_KEYCLOAK.md](../deploy/LOGIN_KEYCLOAK.md).
- **Not yet:** no second provider (L2c), no fresh login on Approve (L3), and no Shyntr (L4).

## Connect GitHub with a device code (ADR-038 A4 CN5)

A profile page can connect your **whole GitHub account** to the profile with a code you type at GitHub, instead of a pasted token. It is an **additional, labelled class**, never the default: the fine-grained token of one repository (D79) stays the default and the card says "Least privilege: no" beside this one, because the token reaches **every repository your account can** (the `repo` scope: "full access to public and private repositories including read and write access to code", GitHub's scopes page, read 2026-12-24). Nothing here changes D79.

**Once, by you, at GitHub** (the steps are GitHub's, from "Authorizing OAuth apps" in its documentation; the menu names change, so follow the page rather than this line):

1. Register an **OAuth app** under your own account (not a GitHub App). Any name and homepage; the name is what GitHub shows when you approve a code, so make it recognisable (for example "Cirak Bridge").
2. In the app's settings **enable the device flow**: GitHub says it "must first be enabled" there; without it the answer is `device_flow_disabled` and the card says so.
3. Copy the **Client ID** from the app page. No client secret is created or needed for this flow.
4. Set `console.github_client_id` (`CIRAK_CONSOLE_GITHUB_CLIENT_ID`) in the **Bridge's** environment, then restart the Bridge by your own restart path. This guide does not do it.
5. Tokens: an app registered **before 2027-01-05** may issue a token that does not expire; GitHub states that from that date "newly registered ... OAuth apps ... will only support expiring user access tokens" (eight hours, with a refresh token). **Refreshing is not built (CN7)**, so a token that comes with an expiry or a refresh token is **not stored** and the card says `expiring_token`. Until CN7, register the app before that date, or keep to the pasted token.

**Then, on the profile page:** press **Connect GitHub (all my repositories)**. The page shows, **to the operator who pressed the button, on the console only** (the code is drawn only for a request that came through the Bridge's dashboard socket, which the console gate uses, and whose operator name is the one who pressed Connect; the dashboard's own `CIRAK_DASHBOARD_ADDR` listener never draws it; any other operator who opens the page sees "a connection is in progress, started by another operator" and no code), a code (for example `WDJB-MJHT`), the link `https://github.com/login/device` (always the address in the Bridge, never one taken from GitHub's answer), the time left and a Cancel button, and reloads every five seconds. Open the link **only if you pressed Connect just now** and enter exactly that code; GitHub shows the app's name before you approve. When you approve, the token goes into the profile as the secret `github_token` (0600, the same store as a pasted one, shown on the card as connected with a fingerprint and "no expiry known; reconnect or revoke it at github.com/settings/applications"). **Reconnecting replaces it at once**, and the new token reaches all your repositories, not only the one a pasted fine-grained token may; when a token is held, the row says so above the button. The page does not show which GitHub account the new token belongs to and there is no hold or confirmation step (the account's name and the 60-second hold of the design's threat 8 are **not built** in this version): check the app's name at GitHub before you approve. One connect runs at a time in the whole Bridge.

**Where it works:** the same rule as the secret forms (the profiles socket is on and the harness server does not run as the Bridge's own user); no helper container is needed, because the Bridge speaks GitHub's HTTPS endpoints itself (`github.com`, port 443). **Residual (stated, not solved):** a process of the Bridge's own user can read the stored token as it can a pasted one; the token is in the Bridge's memory from GitHub's answer to the store write; revoking is at GitHub, for the app as a whole.

**Ends the card can show:** `denied` (cancelled at GitHub), `code_expired` (the 15 minutes passed), `timed_out`, `flow_disabled`, `bad_client_id`, `unreachable`, `refused`, `expiring_token`, `scope_missing` (the approved token lacks `repo`), `store_failed`, `cancelled`. Each says that nothing was saved.

## Add a worker from the console (D91)

Page: `/workers/add`. Where the Bridge runs as another user than the OpenCode server **and** than every Claude worker (D91's rule; no deployment satisfies it today, because a `single_user` worker runs as the Bridge's own user, so the page shows the reason and no form; container mode, D89, is where it could hold, and its restart path is still open), the page has a form (worker name, `owner/repo`, optionally "reuse the GitHub login of worker X"). Pressing "Add the worker" answers at once with "restart pending"; the Bridge clones the repository, makes the worker's private directories, writes the config keys, **then** restarts through the restart path and checks the worker, and the page `/workers/add/<name>` shows the phase and the two links still needed: the GitHub fine-grained token page (prefilled with the parameters GitHub documents; **you select the repository yourself**, GitHub has no parameter for it) and the Claude login command. The tokens are never typed into the console: the GitHub token is created on GitHub's own page and saved with your own `gh auth login` step on the host (or reused with the optional field).

If the restart cannot be requested or the worker checks refuse, the config is put back and the page says why (`rolled_back`). The page shows the Claude login command with the worker directory and the binary elided to words; the form says that reusing a GitHub login makes the two workers share ONE token (D79). A POST that arrives while a restarted Bridge is still checking the earlier add answers `busy` (one writer). In the current single-user host deployment the page shows why the form is off and the host command (`cirak worker add NAME --repo OWNER/REPO`), which prints the same links and waits for the logins.

## Prepared change (proxy, forward-auth, cookies, DNS)

This is the change the desk prepares and the operator applies; the gate refuses a request that does not carry what it names.

- **One oauth2-proxy instance per host**, with a host-only cookie: `console.<domain>` and `code.<domain>`, never one cookie for
  the parent domain (code-server renders extension webviews, and a domain cookie would be reachable by a compromise of that
  host). Name the cookie with a `__Host-` prefix (it defeats cookie tossing from a sibling application) and set
  `--cookie-samesite=lax`, `--cookie-httponly=true` and `--cookie-secure=true` explicitly (the oauth2-proxy overview documents
  `HttpOnly` and `Secure` as defaults; name them anyway).
- The identity headers by `--set-xauthrequest` (or, with the alpha configuration, `injectResponseHeaders`), `--reverse-proxy`
  with `--trusted-proxy-ip` set, `--authenticated-emails-file` with one email, no `--trusted-ip`, no `--pass-access-token`.
- **Traefik:** the routers `console` and `code` share one `forwardAuth` middleware chain whose `authResponseHeaders` list the
  identity headers and, preferred, the gate secret header; the fallback is a `headers` middleware carrying the secret
  (with `trustForwardHeader`, the entry-point `trustedIPs`, `aliasHeadersStrategy` and `maxResponseBodySize` set, and
  `tls.insecureSkipVerify` false). The backend transport verifies the gate's certificate. The Traefik API and dashboard do not
  expose dynamic configuration.
- **`cirak.<domain>/mcp` gets no forward-auth:** it keeps its bearer token (ADR-019) and is not part of this change.
- Firewall instances `console` and `code`, the code-server unit, its certificate and password, the user unit for
  `cirak console serve` with its `0600` secret file, and DNS for the two hosts.

- **No request-body logging anywhere in front of the gate** (ADR-038 A2 HP1, review #1485 P3-2): a profile secret travels once, in the body of a `POST` to
  `/profiles/{name}/secrets/{secret}` and `/profiles/{name}/opencode` (a body is a configuration, never a key, but keep it out of the log too), and TLS ends at the proxy. In **nginx** keep `$request_body` out of every `log_format` and `access_log`; in
  **oauth2-proxy** leave request logging to the standard format (no `--request-logging-format` with a body, no debug mode in production); in **Traefik**
  leave the access-log `fields` without request content and switch off debug logging; a **WAF or tracing sidecar** must not capture bodies of `POST /profiles/*`.
  The gate and the Bridge never log a value; the proxy is the one place this repository cannot test. A profile page that carries write forms must also tell
  the operator to **decline the browser's offer to save the password-type field** (`autocomplete="new-password"` does not stop every manager). The `description`
  of a profile is shown to Chat in `list_catalog`: it is **not a secret field**, and the secret **name** is a label, not a value.

No secret value belongs in this page, in the repository or in a worker's output: the gate secret file, the oauth2-proxy
client secret and cookie secret, and code-server's `hashed-password` are set by the maintainer on the host.

## Deep link ("Open in VS Code")

The session page shows `https://<code host>/?folder=<root>` only for a session the dashboard lists, built from that session's
own admitted root, percent-encoded, with the host of `console.code_url`; nothing from the request reaches it (invariant 5). The
builder refuses a root that is not byte-equal to an admitted one, a relative path, a path with `..`, a NUL or a control
character, and a code host that is not https or not in `console.code_hosts`. A `#`, `?`, `&`, `+`, `%`, space or non-ASCII
character in a root is percent-encoded and round-trips.

code-server resolves the folder to open in this order (its FAQ, read 2026-12-01): the `workspace` query, then `folder`, then
the command line, then the last opened workspace or directory; the link always supplies `folder`. **The link is a convenience,
not a confinement:** code-server can open any folder the `cirak` user can read.

**code-server as a `cirak` user service.** Bind a private address (`--bind-addr <private ip>:<port>`) with TLS (`--cert`,
`--cert-key`); `--disable-telemetry` and `--disable-file-downloads` are documented. These flags were not found in the code-server
documentation that was read, so do not put any of them in a unit without checking `code-server --help` on the deployed version:
`--disable-update-check`, `--disable-file-uploads` and `--disable-workspace-trust`. `loginctl enable-linger` for a user
unit is UNVERIFIED for code-server. **Workspace Trust:** the link opens agent-touched and third-party content in an editor with
a terminal, and Workspace Trust is what restricts tasks, workspace terminal profiles and extensions in an untrusted folder. Do
not disable Workspace Trust and do not pre-trust the roots; verify the deployed version's support and default before enabling
the link (UNVERIFIED in the documentation read).

**Second factor.** A code-server session is an editor and an integrated terminal as the user that runs it (it is how the product
works; the documentation read does not state it, so it is UNVERIFIED in the docs). That user's home holds the Bridge token
file, the OpenCode password, the TLS key and the CLI login. Use forward-auth **and** code-server's own password
(`hashed-password` in its config, set by the maintainer); `--auth none` is not recommended and was decided against (D44 Q2): with
it any request that reaches the private port with a valid Host gets a shell, and the port is protected only by the firewall
instance and the forward-auth. code-server's documentation says never to expose it to the internet without authentication and
encryption, and it rate-limits password attempts.

## Restarting after an upgrade, and the code-server extension (rc.7 live findings)

**The console gate is its own user unit** (for example `cirak-console.service`, `cirak console serve`). Replacing the binary does not restart it: after rc.7 was
installed, `cirak restart` restarted the Bridge and the gate kept running the old binary, so the console changes were not live. `cirak restart` and `cirak upgrade`
now restart every cirak user unit (`cirak.service`, `cirak-<name>.service`) whose process runs the replaced binary, and name one that cannot be restarted with the
`systemctl --user restart <unit>` to run by hand; `cirak status` prints `stale: <unit> runs a replaced binary` for each (`cirak doctor` runs exactly one command, ADR-027 S3, so it does not list units). The unit list and each unit's
process are read through `systemctl --user` and `/proc/<pid>/exe` only; a unit of another user, or a binary run from another path, is not touched.

**The attach extension reaches code-server only by an operator step** (whether it then attaches in a live code-server is UNVERIFIED, see below). **From a release (no Node on the host):** the release ships the pinned
package as `cirak-attach-0.1.0.vsix`, listed in `checksums.txt` and so covered by its Sigstore bundle. Run, as the user that runs code-server and with the `cirak` binary of that same release: `cirak console install-extension --from-release v0.2.0` (the tag you installed).
It validates the tag, finds code-server, then downloads over https from the fixed release base only `checksums.txt`, `checksums.txt.sigstore.json` and the package, **verifies the signature over `checksums.txt` first** (the identity must be this repository's `release.yml` at that tag),
and requires the package's sha256 to equal both its `checksums.txt` entry and the value compiled into the binary; a release without a bundle, with another tag's signature, without the package, or whose package is not the pinned one is refused with nothing run. There is no flag that
skips the signature. The install itself is the one below (a private copy of the verified bytes, a fixed argument list). The release pipeline builds the package with Node (the major in `PINNED.json`), stops if it is not the pinned bytes, and rebuilds it on another runner image before the draft can be published;
that pipeline has not run for a real tag yet, so the first release that carries the package is the first live check of `--from-release` (UNVERIFIED). **Or build it yourself:** build the pinned artifact (`node build.mjs` in `extension/cirak-attach`, Node 22.13 or later; it prints
the sha256 that is pinned in the binary), then run, as the user that runs code-server: `cirak console install-extension --vsix extension/cirak-attach/dist/cirak-attach-0.1.0.vsix`.
It refuses a file whose sha256 is not the pinned one, runs `code-server --install-extension <copy>` with a fixed argument list (no shell), on a private temporary copy of the bytes it verified (never on the path you gave) and checks that code-server now lists
`cirak.cirak-attach@0.1.0`. `cirak console install-extension --check` (read-only: `code-server --list-extensions --show-versions`) reports `attach extension missing` or `outdated` and exits 1; it is a separate command because the doctor runs one command only.

**Workspace trust.** code-server opens a folder in Restricted Mode until it is trusted, and the extension is inactive there (it runs a terminal; its manifest declares untrusted
workspaces unsupported). Trust the lifecycle roots only, from code-server's "Manage Workspace Trust" on a lifecycle root or its parent; never set
`security.workspace.trust.enabled` to `false`. Cirak does not write code-server's settings or its trust store. **UNVERIFIED:** how code-server hands the deep link's query to the
extension (a `UriHandler` and a "paste the link" command are registered) needs a live code-server.

**Settings and the rc.8 finding (task #1185).** `cirak console install-extension --print-settings [--config path]` prints the extension's settings.json keys from the effective
configuration (no secret; the OpenCode password stays a file path; a key it cannot print is a note on stderr and the exit is 1). The rc.8 run showed that code-server 4.146.0
hands no page query to an extension, so the link opens the folder and nothing else (ADR-037 DESIGN-QUESTION 1), and that a host whose dashboard is a Unix socket has no loopback
`cirakAttach.consoleUrl` (DESIGN-QUESTION 2). Both are the maintainer's to decide; the attach itself stays UNVERIFIED in a live code-server.

**The folder session picker and the dashboard socket (task #1201, D72 items 1 and 2).** The maintainer chose the folder (DESIGN-QUESTION 1 (c)) and the socket (DESIGN-QUESTION 2 (a)).
When you open a **trusted** session folder, the extension reads the console list once (GET only) and looks for the sessions whose directory is that folder: exactly one idle session is
offered in a notification **Attach to `<harness>:<id>`**, several in a quick pick, a busy one shows the watch-only banner, and none shows nothing. Attaching still asks for the writer
confirmation and re-reads the list first. The paste-link command ("Cirak: Attach to a session from its link") stays. Set **exactly one** of `cirakAttach.consoleSocket` (the path of
`dashboard.socket`; code-server must run as the Bridge's user, and the socket must be yours, `0600`, in a `0700` directory of yours, as the dashboard makes it) and
`cirakAttach.consoleUrl` (a loopback `dashboard.addr`); `--print-settings` prints the one that matches your dashboard. Over the socket the extension knows no address of the console,
so a busy session's banner offers only "Tell me when it is idle": open the session's page at the console's own address yourself. How this behaves in a live code-server is UNVERIFIED.

## Terminal commands

The session page also shows commands as text to copy; no button runs anything. A line is built only from a session ID that
passes its strict pattern (a lower-case UUID for Claude Code, `ses_` followed by letters and digits for OpenCode), never from a
title or a path, and is omitted otherwise.

- Claude Code: `claude --resume <session-id>`. The official sessions documentation says it can be run from any directory.
  **Do not resume a session in a terminal while Cirak is running a prompt in it:** Cirak does not prevent it (ADR-021 D14 Q1
  accepts the residual risk and tells operators not to resume concurrently). The behaviour of two writers in one session is
  not verified.
- OpenCode: `opencode attach <harness.opencode.url> --session <id>` (the page shows your session's id). This form is UNVERIFIED: the per-session flag `--session` was read from
  the OpenCode v1.19.6 source (ADR-037 S1), not run against your install; replace `<harness.opencode.url>` with your `harness.opencode.url` (a loopback address) and run
  `opencode attach --help` before relying on it.

For a Claude Code session the link also carries `harness=claudecode&session=claudecode%3A<uuid>` (ADR-037 S2); the attach extension then runs `claude --resume <uuid>` in the session's listed directory only when no other
claude holds it: the Bridge's single-writer process scan must answer `none`. In `single_user` mode the Bridge scans its own user's processes for a claude that carries the session's id
(`claude --resume <uuid>`, D74 / ADR-035 S3a; with the worker profile also by directory, S3); the two-user mode has no scan, and the extension then offers the console detail view only. The
session's console page shows the same verdict in its header: `single writer: no other claude holds it`, `… held by another claude, pid <n> (watch-only)` or `… unknown (scan did not finish)`.
A claude that opened the session from its own `/resume` picker is not seen by the scan; the writer confirmation still asks you. Set
`cirakAttach.claudeBinary` (absolute) and, for a worker profile, `cirakAttach.claudeConfigDir`. Whether it works in a live code-server is UNVERIFIED.

A busy session (a running prompt, a held guard, a pending permission, an unknown outcome, a question waiting for an answer, or a holder of a Claude session) is **watch-only**: the extension shows why and the take-over text (the commands you run yourself; it never interrupts, releases or answers anything) and offers the console detail page or "Tell me when it is idle". The second
polls the console with GET only, every 5 s for at most 5 minutes, under a progress notification with a **Cancel**, and offers the writer attach (with the usual confirmation) only when the session reads idle. A session whose state is unknown, or a Claude session whose single-writer scan is unknown, cannot resolve by waiting: it offers only the detail page (D71). How the banner and the wait behave in a live code-server is UNVERIFIED.

## Acceptance checklist

The desk runs it after the prepared change is applied and records the exact status per case; never guess.

| # | Case | Expected |
| --- | --- | --- |
| 1 | no session cookie on the console host | `401` from the auth endpoint through forwardAuth (or a `302` to the sign-in only if the deployment added an error-redirect; record which), and no upstream call |
| 2 | a forged `X-Auth-Request-*` pair with no session cookie, on every router that carries the secret | the same status as case 1, never `200` |
| 3 | a valid session whose identity is not on the allowlist | `403` and one `outcome=refused reason=identity` journal line |
| 4 | a request straight to the private port without the secret header | `403`, zero upstream calls |
| 5 | `Origin: https://evil.example` -> `403`; no `Origin` on `GET` -> `200`; `Origin: null` -> `403` | as stated |
| 6 | `POST`, `PUT`, `DELETE` -> `405`; a path outside the allowlist -> `404`; a `GET` with a body -> `400` | as stated |
| 7 | the code-server WebSocket works through Traefik with the Host unchanged | works |
| 8 | `/mcp` still works with its bearer and has no forward-auth | works |
| 9 | the gate secret appears on no router without forwardAuth and in no client response (the preferred delivery, with an auth-only oauth2-proxy), or the forged-identity test of case 2 fails closed (the fallback) | holds |
| 10 | the `401` or `302` that an unauthenticated request receives carries no gate-secret header | holds |

## Limits

- Redaction is a convenience: a secret that matches no pattern is still shown on the timeline, and one split across two parts or
  messages is not caught (docs/deploy/DASHBOARD.md). Tool outputs and bash command text are collapsed by default.
- Cirak does not see the text a person types in Claude Chat until it arrives as `send_prompt`; the timeline is not a full chat
  transcript.
- **The Overview is navigable (rc.6 hotfix, D68).** The repository name, each state chip, the running figure and the state-bar legend are plain GET links to
  `/sessions?repo=<12 hex>&state=<word>` (the repository key is the first 12 hex characters of the SHA-256 of the root; the root itself is never in a URL; the
  state words are `idle`, `running`, `waiting` / `waiting_for_permission`, `unknown`, `stalled`) or, for completed and failed executions, to `/executions`. The gate forwards
  `repo`, `state` and `harness` (`opencode`, `claudecode`) on `/sessions` only, each in that one valid form, and drops any other value or key without an error. A
  filtered Sessions page says what it is filtered by, has a "Clear filter" link and does not refresh itself (the live list would drop the filter); Refresh reloads it.
- **A plain "not found" on a page the console lists.** The gate and the dashboard share one route table, so an allowlisted page such as `/sessions` that answers 404 means the
  Bridge's dashboard is a different build than this console (restart the Bridge after an upgrade). The gate passes the 404 through unchanged and writes one journal line
  `console_access` with `outcome=upstream_not_found`, `reason=route_not_served` and the route template; a path the gate itself refuses is `outcome=refused`, `reason=path`.
- The gate writes one `console_access` journal line per request, refusals included; a client that keeps sending refused
  requests produces one line each. Size or rate-limit the journal accordingly; the `rate` reason marks the lines written while
  a peer is blocked. Nothing is sampled or dropped.
- The dashboard lists the Claude sessions that `list_sessions` admits by root (single-user mode) on each refresh, through the same
  admission, and reuses one discovery for at most 2 s; a failing Claude discovery shows the Claude part as unavailable (`Health`:
  `unavailable (budget)` or `unavailable (error)`) and leaves the OpenCode list intact. The explicit `acl.sessions` entries are
  listed as before.
