# ADR-038 Amendment A18: every sign-in from the person, once per machine, in their own volume (CLAUDE-LOGIN-1 and -2, D185, D186)

Status: proposed (tasks #2425, #2445, #2468). It turns D185 and D186 into a design and a plan for the move. No product code is written by this record. It changes no D-item: where they meet an
earlier decision (D90, D99, ADR-038 A4, A9 in PR #1867, ADR-042, ADR-044's one-run pass in PR #2376), the meeting point is a design question (section 11).

## 0. Summary

- **D186's rule:** nobody's token or API key goes to a machine somebody else shares, and nobody uses another person's login. For v0.1.0 an agent runs on a person's own machine or in
  their own container on the server; on a machine somebody else shares, no agent runs and no login is asked (after v0.1.0).
- **There is one volume for each person on each machine, `cirak-login-<owner>`**, on that machine's rootless workspace daemon. It holds that person's sign-ins of **Claude Code and OpenCode** and the API
  keys they typed for that machine. Only that person's containers on that machine mount it. **Cirak never lists, inspects, reads, copies or logs** it. In v0.1.0 OpenCode is covered by the
  typed keys and by its Claude route only; its own sign-ins wait for their place to be known (DQ-L-4), which departs from D186 (5) and is the maintainer's to decide.
- **The login is asked from the person, not from a store of Cirak's.** With no sign-in of theirs on a machine, the first job there waits, and the person sees **"This machine needs your sign-in"**:
  in the console, and from Chat as **a link and a plain sentence, never a code**. The job **goes on by itself** after the sign-in, or ends after **30 minutes**.
- **A Claude subscription:** Anthropic's link and the unmodified `claude` in the person's container finish it; there is no token field. **An API key** (DeepSeek, OpenRouter, Anthropic and
  others): typed in the console, passed through the Bridge to that machine **in memory only, never in the store, a log, the audit or an error**, and written into the volume by a process of that
  person's container. **The console and the Bridge do see the value, for the length of that one request**; whether it may go on to a machine that is not the server is DQ-L-8.
- **D90's store of harness logins and keys goes**, after each person's new sign-in has been seen to work; publishing and git tokens stay in the profiles. **The maintainer's keys are never
  another person's default.**
- **To try live first:** several containers on one volume while a login renews (section 6): UNVERIFIED on the pages; if it fails, **one Claude run at a time** for a person on a machine.

## 1. What the pages say (read 2026-12-29)

| # | Fact | Source |
|---|---|---|
| P1 | "developers may not collect, store, or intermediate Claude.ai credentials or session tokens"; Anthropic does not permit "to route requests through Free, Pro, Max, or Ultra plan credentials on behalf of their users" | https://code.claude.com/docs/en/legal-and-compliance |
| P2 | An end user may sign in "to the unmodified Claude Code binary with their own Claude subscription, including where a platform hosts Claude Code"; "Each end user must authenticate with their own Anthropic API key, Claude subscription plan credentials" | same page |
| P3 | "On Linux, credentials are stored in `~/.claude/.credentials.json` with file mode `0600`"; with `CLAUDE_CONFIG_DIR` set, Claude Code keeps `.credentials.json` under that directory; settings, session history and plugins move there too | https://code.claude.com/docs/en/authentication, https://code.claude.com/docs/en/settings |
| P4 | `claude auth status` shows "authentication status as JSON. Use `--text` for human-readable output. Exits with code 0 if logged in, 1 if not." `claude auth login` and `claude auth logout` sign in and out | https://code.claude.com/docs/en/cli-reference |
| P5 | In a container: "use the login URL shown above the terminal's paste prompt. Copy it into your browser, sign in there, then paste the code the browser shows into that prompt"; to keep the sign-in, mount a volume at `~/.claude` and set `CLAUDE_CONFIG_DIR` to it | https://code.claude.com/docs/en/devcontainer |
| P6 | `CLAUDE_CODE_OAUTH_TOKEN` (made by `claude setup-token`, one year) ranks above a `/login` sign-in in the authentication order | https://code.claude.com/docs/en/authentication |
| P7 | "Once the stored login expires and can't be refreshed, run `/login`"; "Using Claude Code doesn't extend the login" | same page |
| P8 | Nothing on several processes sharing one configuration directory, locks or refresh races | the pages above: **UNVERIFIED** |
| P10 | "From v2.1.318, its `loginExpiresAt` field gives" the latest expected end of the sign-in (a date or `null`); `claude auth status` also names `authMethod` (`none`, `claude.ai`, `oauth_token`, `api_key`, `api_key_helper`, `third_party`). The workspace image must pin Claude Code v2.1.318 or later | https://code.claude.com/docs/en/cli-reference |
| P11 | A Claude Console sign-in without an API key "is stored outside the configuration directory"; `claude auth login --console` exists | https://code.claude.com/docs/en/authentication (the stored place), https://code.claude.com/docs/en/cli-reference (`--console`) |
| P12 | The pages describe a **terminal prompt** for the one-time code ("paste it into the terminal at the `Paste code here if prompted` prompt", "press `c` to copy the login URL"); that `claude auth login` reads the code from a plain standard input, without a terminal, is **NOT STATED** | https://code.claude.com/docs/en/authentication, https://code.claude.com/docs/en/devcontainer: **UNVERIFIED** |
| P13 | That `claude` writes the sign-in only when it has finished (so a cancelled sign-in leaves no file) is **NOT STATED**; which settings files may set `apiKeyHelper` is on `settings-reference`, not read | the pages above: **UNVERIFIED** |
| P9 | Nothing states a rule on several people sharing a subscription; OAuth is "intended exclusively for purchasers" and assumes "ordinary, individual usage" | legal-and-compliance (an inference, not a stated rule) |

| O1 | OpenCode substitutes values into its configuration: "Use `{env:VARIABLE_NAME}` to substitute environment variables" and "Use `{file:path/to/file}` to substitute the contents of a file"; a missing file "will be replaced with an empty string" | https://opencode.ai/docs/config/ |
| O2 | OpenCode's Claude route: "Claude Agent runs Claude Code on your machine, so install Claude Code 2.1.248 or later and sign in first" (`claude auth login`) | https://opencode.ai/docs/providers/ |
| O3 | Where OpenCode keeps the credentials of `/connect`, whether `opencode auth` reports "no credentials" by an exit code, and anything on several processes sharing them: not on the pages (`opencode debug paths` is documented and prints OpenCode's paths) | https://opencode.ai/docs/cli/, https://opencode.ai/docs/providers/: **UNVERIFIED** |

Read through a fetch tool, which returned the quoted sentences verbatim (some of O1 to O3 came from parts of long pages the tool summarized: re-read them before a slice relies on them). None of this is a legal opinion.

## 2. What the code does today (only what this design needs)

D185 says a read-only check of today's D90 code runs elsewhere; this record does not repeat it. What it relies on:

- Each workspace has a host directory `<state>/<id>/claude`, mounted at `/home/ws/.claude` (`CLAUDE_CONFIG_DIR`); the profile's `settings.json` and the git configuration are bound from
  there; the workspace's transcripts are read from it for the export.
- A profile holds up to 16 write-only secrets; an OpenCode body names them by reference, and they are rendered into the workspace's private `<state>/<id>/profile/` and bound read-only
  under `/run/secrets/` (D90, ADR-038 A2). A profile may hold `claude_oauth_token` (option A: the in-container wrapper sets `CLAUDE_CODE_OAUTH_TOKEN` from it) or `claude_credentials`
  (option B: seeds the workspace's `.credentials.json` once, at create), and `github_token` (the device-flow token).
- The console's Connect (ADR-038 A4) has two Claude accounts, `claude` and `claude_login`, run in throwaway `cirak-cn-` containers, whose result goes into the profile store.
- The Docker client's allowlist has **no `/volumes` route**: Cirak cannot list or inspect a volume today.

The audit of the project's other chat, handed over by the desk (#2429), each line checked against `main`:

| Where | What the code does |
|---|---|
| `internal/profiles/connect.go` (`AccountSecret`) | the profile store holds the Claude accounts as `claude_oauth_token` and `claude_credentials` |
| `internal/workspace/docker/profile.go` (option B) | the stored login is written as `<state>/<id>/claude/.credentials.json` of each new workspace (0600), a copy per workspace |
| `internal/workspace/docker/profile.go` (option A) | the stored token is rendered into the workspace's private `<state>/<id>/profile/` and bound read-only at `/run/secrets/claude_oauth_token`, a copy per workspace |
| `internal/workspace/wsrun/run.go` (`ClaudeTokenFile`, `ClaudeTokenEnv`) | the wrapper reads that file and puts `CLAUDE_CODE_OAUTH_TOKEN` into the child's environment |
| `internal/workspace/docker/body.go` (`BuildBody`) | the claude directory is a bind of a **per-workspace host directory**, not a volume |
| `internal/dashboard/connections.go` (`connAccounts`) | the console's card offers the two Claude rows that lead to storing a token |

Each of these puts a token in a place Cirak writes or holds. D185 and D186 end them for harness logins. Two plans go with them (the desk, #2429):
**ADR-038 A4's Claude Connect is not built as planned**, and **ADR-042's plan to send a token to a machine is dropped**.

## 3. Who may mount the volume

- **One volume for each person on each machine.** Name `cirak-login-<owner>`, with `<owner>` the ADR-044 owner; it is a named volume of **that machine's** rootless workspace daemon, so its
  files belong to that daemon's user, not to the Bridge's. **That is not a wall against the Bridge:** the Bridge is the daemon's client and can start a container that mounts the volume (the
  sign-in helper of section 5 does exactly that). What keeps the volume to its person is **a rule kept in code**: the allowlist has no `/volumes` route and no inspect, and the Bridge names the
  volume only in the create bodies of that person's workspace containers and of their sign-in helper. L2's test pins it: **no create body of any other shape names `cirak-login-`**. A person with
  two machines has two volumes and signs in on each. Until ADR-044's owners exist every workspace has the owner `default`, so **one machine is one person's**; once owners exist, **a second
  person on that machine is asked for their own sign-in**, in their own volume (D186 (4)).
- **Mounted** at `/home/ws/.cirak-login` in that owner's workspace containers and in the sign-in helper of section 4, and nowhere else: never a proxy, cleaner or export container,
  never another owner's container, by default not the `untrusted` template (DQ-L-6), and never Cirak's own process.
- **Inside it:** `claude/` is the workspace's `CLAUDE_CONFIG_DIR` (P3, P5); `keys/<name>` holds an API key the person typed, `0600`, one file per key; OpenCode's own sign-ins go where
  OpenCode keeps them once that place is known (O3, DQ-L-4).
- **Per workspace, on top of it:** `settings.json` (read-only, rendered as today) and **`projects/`** (read-write, the host directory `<state>/<id>/claude/projects`), so each workspace's
  sessions stay apart and the export finds them (D83 item 5). `history.jsonl` and plugins stay in the volume: they are the person's own and Cirak does not export them.
- **What Cirak does with it:** names it in the container's create body, and nothing else. **The allowlist keeps no `/volumes` route and no volume inspect.** The daemon creates it on first use;
  Cirak never lists, inspects, reads, copies or logs it.
- **Backup and removal:** the person's or the operator's, with the daemon's own tools. Never automatic: when an owner is removed, the console names the volume and gives the one command,
  run by a person with a typed name.

## 4. "This machine needs your sign-in"

- **How the job finds out, without reading a credential.** Before a harness starts, the in-container wrapper checks what the job will use:
  - a Claude subscription: `claude auth status` with stdout and stderr thrown away, the **exit code only** ("Exits with code 0 if logged in, 1 if not.");
  - an API key: that `keys/<name>` exists and is not empty (`stat`), never its content;
  - an OpenCode sign-in of its own: UNVERIFIED (O3), so not offered in v0.1.0 (DQ-L-4).
  The wrapper reports `ready` or `needs_sign_in` with the harness and the key's name, nothing else.
- **What exit code 0 means:** some credential, not necessarily the person's sign-in. These rank **above** a `/login` sign-in (https://code.claude.com/docs/en/authentication,
  "Authentication precedence"): `CLAUDE_CODE_USE_BEDROCK`, `CLAUDE_CODE_USE_VERTEX` and `CLAUDE_CODE_USE_FOUNDRY`; `ANTHROPIC_AUTH_TOKEN`; `ANTHROPIC_API_KEY`; an `apiKeyHelper`
  (in a settings file; which settings files may set it is UNVERIFIED, P13, so the pinned `settings.json` is the only one Cirak relies on); `CLAUDE_CODE_OAUTH_TOKEN`; profile and federation credentials; a key `/login` saved. Before a job that is
  enough; for the move of section 9 it is not.
- **The waiting job.** The execution takes the state `waiting_for_sign_in`: nothing has run, the guard of the session is held, the run counts against no limit. It **goes on by itself**:
  the Bridge checks again when the sign-in of section 5 ends, and every 30 seconds by the same exit code. It waits at most **30 minutes** (DQ-L-1); then it ends `SIGN_IN_TIMEOUT` and nothing
  has run. **A cancel** ends the job and stops the sign-in helper; nothing is written if `claude` writes the sign-in only when it has finished, which is UNVERIFIED (P13): L1 checks that a cancelled
  sign-in leaves no file. **A Bridge restart or a removed machine** while a job waits ends it `interrupted` with the reason, never a wait without end. **Several jobs waiting for the same
  sign-in** all go on after it, each holding the guard of its own session, in the order they came (with the lock of section 6, one Claude run at a time).
- **The new state is learnt by every closed set that holds states:** the execution states, the MCP status words, the history store's set (`internal/history` refuses a state it does not
  know, so without it a waiting job leaves no line in the record), and the console's words. L2 adds it to all four.
- **The console** shows, on the job and on the machine's card: "This machine needs your sign-in for Claude Code (or: for the key `<name>`). Sign in" and the two ways of section 5.
- **Chat** gets, in `get_execution_status`, **a link and a plain sentence, never a code**: "This machine needs your sign-in. Open <link to the console's sign-in page of this machine>; the
  job goes on by itself." The link carries the machine and the harness, no secret and no one-time value.

## 5. Signing in

- **A Claude subscription** (D186 (2)): the console's sign-in page starts a throwaway **sign-in helper** container of that person on that machine (the workspace image, the volume, no other
  mount, egress to Anthropic only: the exact host names are not on the pages read, so L1 records the names the sign-in reaches and A17's filter takes that list) running the unmodified `claude auth login`, never `claude auth login --console` (a Console sign-in without a key is kept outside the configuration directory,
  P11, so the volume would not hold it). The page shows Anthropic's link that `claude` prints (P5) and one field for the code the browser shows; the code goes to the program's terminal
  prompt through a pseudo-terminal the helper holds (the pages describe only a terminal prompt, P12: **L1 first checks that `claude auth login` runs in a container this way and what it
  prints**, before L2 builds the page), and is **not stored or logged**; the sign-in itself is made inside the container by `claude`. The other way: `claude auth login` in a terminal of
  the workspace. There is no token field anywhere (DQ-L-2).
- **An API key** (D186 (3)): the console's form takes the key's name (the name its OpenCode body or Claude setting refers to) and the value. The Bridge holds the value **in memory only** for
  this request and gives it to a short `exec` in the person's sign-in helper container, **on its standard input**, where a fixed command writes `keys/<name>` (`0600`). The value is
  **never in the store, a log, the audit or an error**: the audit line names the machine, the owner and the key's name; an error names the step. The value is kept in memory only for that request and **not guaranteed zeroed** (a Go string, the JSON decode and the
  request body leave copies until they are collected). **The key's name has a closed shape**, `^[a-z0-9][a-z0-9_-]{0,31}$`, so a `/` or `..` is refused before anything runs.
- **A machine that is not the server** (a node, ADR-042 A2): the exec goes over the machine link, so **a frame carries the key** for that moment and the node and its filter see it. Whether
  that is allowed is **DQ-L-8**. Until it is decided, a key is typed only for the server's own machine, and a node machine gets a Claude sign-in only.
- **How a harness reads a key:** OpenCode through `{file:/home/ws/.cirak-login/keys/<name>}` in the rendered configuration (O1), so the value is never in a rendered file; Claude Code
  through the pinned `settings.json`'s `apiKeyHelper` that prints `keys/<name>`, only when the person chose a key for Claude. A key for Claude **ranks above** their subscription (section 4),
  and the console says so where the key is typed.
- **OpenCode's Claude route** (O2) uses Claude Code's sign-in in the same volume: no second sign-in.

## 6. Several containers on one volume while a login renews

A person's workspaces on a machine run together, each with the volume. The pages say how the credentials file is stored (P3) and when the login ends (P7), and **nothing** about two
processes renewing it at once (P8, O3). Two renewals may race and one container keep a token the other made stale. Whether it happens is **UNVERIFIED**.

**Steps for the maintainer, live, with the maintainer's own login** (no worker uses it):

1. Make a test owner's volume and two workspaces of that owner on one machine. In one of them, `claude auth login` once (P5).
2. In both, `claude auth status; echo $?` (expect 0).
3. In both at once, a loop of short calls: `while true; do claude -p "say ok" >/dev/null; echo "$(date -u +%T) $?"; sleep 60; done`, for **24 hours**, long enough to pass at least one
   renewal of the access token (its length is not on the pages).
4. During the run, as the daemon's user only, note the **inode and modification time** of `claude/.credentials.json` in the volume (`stat -c '%i %Y'`), never its content.
5. Pass: no failed call in either loop, status still 0 in both at the end.
6. Fail: write down the first failing minute in each loop and the stat lines around it, and stop.
7. Once, in a throwaway container with an empty home: `opencode debug paths`, to learn where OpenCode keeps its sign-ins (O3); no sign-in is made for it.
8. **Before the loops (P12, P13):** `claude auth login` without a terminal and with a pseudo-terminal, noting only whether it prints a link and a prompt (never the link itself); a sign-in
   cancelled at its prompt, then whether `claude/.credentials.json` exists; `claude auth status`'s `authMethod` and whether `loginExpiresAt` is there; the version of `claude` in the image.

`scripts/ops/claude-login-live.sh` does these steps on the maintainer's host, as root, with the daemon's user running every container, and prints plain lines without a secret
(the sign-in link of step 2 appears on the maintainer's own terminal only). **Its containers are not the shape of a workspace's** (default capabilities, a writable root, the
daemon's default network): a read-only root or dropped capabilities could change where `claude` writes, so a pass here is for the shared volume, and L2 repeats the check in a
workspace's own shape. **The run uses the maintainer's subscription:** two calls a minute, about 2,900 in 24 hours; a failed call is logged by a closed class (`rate`, `network`,
`sign_in`, `other`), never its text, and only `sign_in` failures speak for the lock of DQ-L-5.

**On a fail, a lock:** the wrapper takes an exclusive lock on `/home/ws/.cirak-login/claude.lock` for the length of a Claude run, so **one Claude run at a time** for a person on a machine; the
others wait in the queue with the reason shown (DQ-L-5). API keys need no lock: they are only read.

## 7. Before a login ends, and a changed key

- **The warning before a login ends:** the Claude sign-in's end date is the one field `loginExpiresAt` of `claude auth status` (P10, from v2.1.318; DQ-L-3); the card warns **7 days** before, and Chat's answers carry the same
  plain sentence. Without that field the warning is the exit code turning 1, and the job waits as in section 4.
- **A key** has no end date Cirak can know; the person may note one when typing it, kept as a date beside the key's name, never with the value.
- **A changed key is typed again on each machine**: there is no store to copy it from, by design. The console lists, per machine, the key names present (by `stat`), so the person sees
  where the old one still is.

## 8. What a run in the container can read

A run runs as the container's user, the same user `claude` and OpenCode run as, so **anything the run executes can read the volume**: the Claude sign-in and every key in `keys/`. What
stays: the egress allowlist bounds where it can send them; Claude's deny rules cover only Claude's tools; the `untrusted` template gets no volume (DQ-L-6). The console says, where a key is
typed: "Jobs on this machine run with your sign-ins and keys, and what they run can read them. Use **a separate key with a low limit** for Cirak, never your main one." A subscription has no such
limit; `claude auth logout` ends it. A9's gateway (a proxy that holds the token) is intermediation (P1) and is not built.

## 9. The move away from the store

1. **The new path first**: the volume, the asking and the sign-in exist.
2. **The check:** `CLAUDE_CODE_OAUTH_TOKEN` **ranks above** a `/login` sign-in (P6). The check that the new sign-in works runs `claude auth status` in a throwaway container of the person and
   takes it as the person's own sign-in only when **`authMethod` is `claude.ai`** (P10): the exit code says some credential works, `authMethod` says which. The container has: none of section 4's variables; `CLAUDE_CONFIG_DIR` the volume's `claude/` with nothing over it; an empty working directory; no `/run/secrets`. For a key: `keys/<name>` present.
3. **Then, and only then:** Cirak stops binding the stored secret, writes an audit line, and the stored secret is **deleted only after** that, through the store's own delete. A failed check
   keeps the stored one in use. **The copies go too**, after the same check: each workspace's `<state>/<id>/claude/.credentials.json` and the rendered files in `<state>/<id>/profile/`.
   **The session history stays where it is**: `<state>/<id>/claude/projects/` is the directory bound over the volume, so nothing moves.
4. **What leaves D90's profiles:** `claude_oauth_token`, `claude_credentials`, and every secret an OpenCode body names as a provider key. **What stays:** publishing and git tokens stay in the
   profiles (`github_token` and secrets no harness names), and the profile's non-secret fields; an OpenCode body names `{file:}` paths in the volume instead of secrets (DQ-L-7).
5. **The console:** no token field for a harness, no Claude Connect; an existing stored secret shows "in use until you sign in on this machine" and its end date.
6. On **the maintainer's host** there is a stored Claude token that **ends on 26 January**, and the profiles may hold provider keys. The maintainer signs in and types those keys once on that
   host; then they leave the store as in step 3. Until then those jobs keep using the stored ones. **The maintainer's keys are never another person's default**: a person without a sign-in of
   their own is asked, never given the maintainer's.

## 10. Slices, in order

The order is **the live test, the volume and the asking, the removal of the store**:

| Slice | What | Test |
|---|---|---|
| L1 | the maintainer's live run of section 6 with step 8 (`scripts/ops/claude-login-live.sh`), and `opencode debug paths` | the result, recorded here; it decides DQ-L-4 and DQ-L-5 |
| L2 | the volume in the create body, the binds on top, no `/volumes` route; the wrapper's check; `waiting_for_sign_in`, the 30-minute bound, the cancel; the console's page and Chat's sentence; the sign-in helper; the key passed on standard input | the fake daemon: the body names exactly `cirak-login-<owner>`; another owner's, a proxy or an `untrusted` body has none, and no create body of any other shape names `cirak-login-`; the key's name outside its shape is refused; `waiting_for_sign_in` is in the execution states, the MCP words, the history store and the console; the fake exec: 0, 1, a failure; a key-shaped value is nowhere in logs, answers, audit or errors; the waiting job goes on after a sign-in and ends at the bound |
| L3 | the move: the check, stop binding, audit, delete; the profile's harness secrets and the console's rows leave | the order is pinned: no delete while the check fails |

## 11. Design questions

- **DQ-L-1 (how long a job waits).** Recommended: 30 minutes, the same for every harness; the operator may lower it.
- **DQ-L-2 (the code field).** The console's one field for Anthropic's one-time code: is it the "token box" D186 (2) rules out? Recommended: no, it is the code P5 tells a person to paste,
  passed to the program and not kept; the workspace terminal stays the other way.
- **DQ-L-3 (the end date).** May Cirak read the one field `loginExpiresAt` of `claude auth status`? Recommended: yes, that field only, for the warning of section 7.
- **DQ-L-4 (OpenCode's own sign-ins).** Where they live is not on the pages (O3). Recommended: in v0.1.0 OpenCode uses typed keys and its Claude route (O2); its own sign-ins come once L1 shows
  the place.
- **DQ-L-5 (if the live test fails).** Recommended: the lock of section 6 (one Claude run at a time per person per machine) over one volume per workspace (a sign-in for each workspace).
- **DQ-L-6 (the untrusted template).** Recommended: no volume in `untrusted`; it cannot run a job with a sign-in or a key.
- **DQ-L-7 (earlier decisions).** D99 (logins in the console) and ADR-038 A4 meet D186. Recommended: D99 stays for GitHub and narrows for harnesses to this record; A4's `claude` and `claude_login`
  accounts and the `cirak-cn-` helper leave; PR #1867 (A9) keeps its layers and drops its gateway option; ADR-044's one-run pass is not used for harness logins or keys; DQ-SU-13 of PR #2376
  is answered by D186: no agent runs on another person's machine.
- **DQ-L-8 (a key to a machine that is not the server; DQ-R2426-1 of review #2458).** May the typed key travel over the machine link, in memory, as the standard input of one exec on that
  node (the node and its filter see it for that moment, and a broken node could keep it), or is a key typed only for the server's own machine, with a node getting a Claude sign-in only, in
  v0.1.0? It meets ADR-042 A2 as PR #2393's head (`48f4052e`) now words D186: "no **sign-in** token is ever sent to a machine" and "an API key typed in the console is passed on
  **in memory only** to that person's own machine". So the question is between this record's narrower rule (a key only for the server's own machine) and A2's broader one (to the
  person's own node too, which then sees it for that moment), no longer between this record and a ban. Recommended by review #2458: the broader one, saying plainly that the node sees
  the key. Until the maintainer decides, this record keeps the narrower rule of section 5.

## 12. Limitations of this record

- Nothing was run: no daemon, no `claude`, no OpenCode, no sign-in. P8, P12, P13, O3 and whether Anthropic's one-time code is usable without the program's own state are **UNVERIFIED**.
- The code was read only as far as section 2 needs; the full D90 check is the other chat's (D185).
- Another person's machine (D186's third row) is after v0.1.0 and not designed here.
