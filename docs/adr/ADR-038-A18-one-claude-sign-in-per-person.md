# ADR-038 Amendment A18: one Claude sign-in for each person, in their own volume (CLAUDE-LOGIN-1, D185)

Status: proposed (task #2425). It turns D185 into a design and a plan for the move. No product code is written by this record. It changes no D-item: where D185 meets an earlier
decision (D90, D99, ADR-038 A4, A9 in PR #1867, ADR-044's one-run pass in PR #2376), the meeting point is a design question (section 9).

## 0. Summary

- **One volume for each person, `cirak-claude-<owner>`**, on the rootless workspace daemon, mounted as that person's `CLAUDE_CONFIG_DIR` in their containers only. The person signs in once
  with `claude auth login`, the unmodified program and Anthropic's own flow. **Cirak never lists, inspects, reads, copies or logs** the volume or anything in it.
- **Cirak learns yes or no** from `claude auth status`, run in the person's container: its **exit code only** ("Exits with code 0 if logged in, 1 if not."), its output thrown away.
- **The stored token goes.** The profile secrets `claude_oauth_token` and `claude_credentials` and the console's two Claude Connect buttons leave. A stored token is **deleted only after**
  the person's new sign-in has been seen to work, never before.
- **API keys stay in the profiles**, for the key owner's own users.
- **To try live:** several containers using one volume at the same time across a refresh of the login (section 4). The pages say nothing about it: UNVERIFIED.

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
| P9 | Nothing states a rule on several people sharing a subscription; OAuth is "intended exclusively for purchasers" and assumes "ordinary, individual usage" | legal-and-compliance (an inference, not a stated rule) |

Read through a fetch tool, which returned the quoted sentences verbatim. None of this is a legal opinion.

## 2. What the code does today (only what this design needs)

D185 says a read-only check of today's D90 code runs elsewhere; this record does not repeat it. What it relies on:

- Each workspace has a host directory `<state>/<id>/claude`, mounted at `/home/ws/.claude` (`CLAUDE_CONFIG_DIR`); the profile's `settings.json` and the git configuration are bound from
  there; the workspace's transcripts are read from it for the export.
- A profile may hold `claude_oauth_token` (option A: bound read-only at `/run/secrets/claude_oauth_token`; the in-container wrapper sets `CLAUDE_CODE_OAUTH_TOKEN` from it) or
  `claude_credentials` (option B: seeds the workspace's `.credentials.json` once, at create).
- The console's Connect (ADR-038 A4) has two Claude accounts, `claude` and `claude_login`, run in throwaway `cirak-cn-` containers, whose result goes into the profile store.
- The Docker client's allowlist has **no `/volumes` route**: Cirak cannot list or inspect a volume today.

The audit of the project's other chat, handed over by the desk (#2429), each line checked here against `main`:

| Where | What the code does |
|---|---|
| `internal/profiles/connect.go` (`AccountSecret`) | the profile store holds the Claude accounts as `claude_oauth_token` and `claude_credentials` |
| `internal/workspace/docker/profile.go` (option B) | the stored login is written as `<state>/<id>/claude/.credentials.json` of each new workspace (0600), a copy per workspace |
| `internal/workspace/docker/profile.go` (option A) | the stored token is rendered into the workspace's private `<state>/<id>/profile/` and bound read-only at `/run/secrets/claude_oauth_token`, a copy per workspace |
| `internal/workspace/wsrun/run.go` (`ClaudeTokenFile`, `ClaudeTokenEnv`) | the wrapper reads that file and puts `CLAUDE_CODE_OAUTH_TOKEN` into the child's environment |
| `internal/workspace/docker/body.go` (`BuildBody`) | the claude directory is a bind of a **per-workspace host directory**, not a volume |
| `internal/dashboard/connections.go` (`connAccounts`) | the console's card offers the two Claude rows that lead to storing a token |

Each of these puts the token in a place Cirak writes or holds. D185 (P1) ends them for a Claude subscription. Two plans go with them (the desk, #2429):
**ADR-038 A4's Claude Connect is not built as planned**, and **ADR-042's plan to send a token to a machine is dropped**.

## 3. The volume

- **One person per machine, until owners exist:** ADR-044's owners are not built; today every workspace has the owner `default`, so there is **one volume for the machine** and
  **one machine is one person's** for a Claude subscription. A second person on the same machine must not sign in there (D185 (3): a shared machine never shares a Claude account); the
  card says so next to the sign-in. Per-person volumes come with owners.
- **Name:** `cirak-claude-<owner>`, with `<owner>` the ADR-044 owner (today only `default`). It is a named volume of the rootless workspace daemon, so its files belong to that daemon's
  user, not to the Bridge's: the Bridge's user **cannot read them** by the operating system's rules, which is stronger than a promise.
- **Who may mount it:** only containers of that owner's workspaces, at `/home/ws/.claude`, with `CLAUDE_CONFIG_DIR` set to it. Never a proxy, cleaner or export container, never another
  owner's workspace. By default **not** the `untrusted` template (DQ-CL-3).
- **What Cirak does with it:** names it in the container's create body, and nothing else. The allowlist keeps no `/volumes` route (a test pins it). It is created by the daemon on first use
  (a named mount of a missing volume creates it); Cirak never lists, inspects, reads, copies or logs it, and puts no file in it.
- **Per workspace, on top of it:** two binds keep what is the workspace's apart: `settings.json` (read-only, rendered by the profile, as today) and **`projects/`** (read-write, the host
  directory `<state>/<id>/claude/projects`). All workspaces work in `/work`, so without this bind their sessions would share one `projects/-work/` folder, and the export would no longer find a
  workspace's transcripts (D83 item 5). `history.jsonl` (the person's typed prompts) and plugins stay in the volume: they are the person's own, and Cirak does not export them.
- **Backup:** the person's or the operator's, with the daemon's own tools as its user. Cirak offers none and never reads the volume to make one.
- **Removal:** never automatic. When an owner is removed, the console says the volume exists and gives the one command that removes it, run by a person (a typed name).

## 4. Several containers on one volume at the same time

A person's workspaces will often run together, each with the volume. The pages say how the credentials file is stored (P3) and when the login ends (P7), and **nothing** about two
processes refreshing it at once (P8). What can go wrong: two refreshes race and one container keeps a token the other one made stale; or a write by rename in one container meets an open
file in another. Whether it happens is **UNVERIFIED**.

**Steps for the maintainer, live, with the maintainer's own login** (no worker uses it):

1. Make a test owner's volume and two workspaces of that owner. In one of them, `claude auth login` once (P5).
2. In both, check `claude auth status; echo $?` (expect 0).
3. In both at once, a loop of short calls: `while true; do claude -p "say ok" >/dev/null; echo "$(date -u +%T) $?"; sleep 60; done`, for **24 hours**, long enough to pass at least one
   refresh of the access token (its length is not on the pages).
4. During the run, from the daemon's user only, note the **inode and modification time** of `.credentials.json` in the volume (`stat -c '%i %Y'`), never its content.
5. Pass: no failed call in either loop, status still 0 in both at the end. A change of inode marks a write by rename, a change of time a refresh.
6. Fail: write down the first failing minute in each loop and the stat lines around it, and stop.

On a fail, the fallback is one volume per workspace, signed in once each (more sign-ins, no sharing), until a lock is known (DQ-CL-4).

## 5. The one sign-in, and how Cirak learns of it

- **Where:** with the least terminal, two ways (DQ-CL-1):
  - (a) **a printed command** the console shows, run by the operator as the daemon's user: a throwaway container of the workspace image with only the person's volume, running
    `claude auth login`; its terminal goes straight to the person, not through Cirak's process;
  - (b) **a terminal of the workspace** in VS Code in the browser (code-server through the console gate): `claude auth login` there. The browser step is P5's URL and code.
    What passes through Cirak's gate is the person's typing, including the one-time code the browser shows; the token itself is made inside the container by `claude`, which talks to
    Anthropic directly. Whether that code is usable by anyone without the program's own state is **UNVERIFIED**.
- **What Cirak learns:** before it starts a Claude job, and on the console's card, Cirak runs `claude auth status` in the person's container with stdout and stderr thrown away, and
  reads the **exit code only**: 0 is "signed in", 1 "not signed in", "ended" is 1 after an earlier 0. It does not read the JSON (DQ-CL-2: the date `loginExpiresAt` would allow a warning
  before the end).
- **What exit code 0 means:** some credential, not necessarily the person's sign-in. In the authentication order (https://code.claude.com/docs/en/authentication, "Authentication
  precedence") these rank **above** a `/login` sign-in: the cloud switches `CLAUDE_CODE_USE_BEDROCK`, `CLAUDE_CODE_USE_VERTEX` and `CLAUDE_CODE_USE_FOUNDRY`; `ANTHROPIC_AUTH_TOKEN`;
  `ANTHROPIC_API_KEY`; the output of an `apiKeyHelper` (a setting allowed in **any** settings file, a repository's `.claude/settings.json` included); `CLAUDE_CODE_OAUTH_TOKEN`; Anthropic profile
  and federation credentials; and an API key that `/login` saved. So exit code 0 means some credential: before a job that is enough (an API key profile may run it); for the move
  of section 6 it is not, and that check runs as section 6 says.
- **A job when not signed in** is refused before it starts, with the sentence "Claude is not signed in for you: sign in once (how)". Nothing is retried with another credential.

## 6. The move away from the stored token

1. **The new path first** (slices CL1 to CL3): the volume, the status and the sign-in exist, and the card shows "Claude: signed in / not signed in".
2. **The trap:** `CLAUDE_CODE_OAUTH_TOKEN` **ranks above** a `/login` sign-in (P6), and so do the other sources of section 5. While option A still sets it, a job uses the stored
   token, not the volume. So the check that the new sign-in works runs `claude auth status` in a throwaway container of the person with: an environment that sets **none** of the
   variables of section 5; `CLAUDE_CONFIG_DIR` the volume and nothing bound over it (no rendered `settings.json`, so no `apiKeyHelper` of ours); an empty working directory (not `/work`,
   so no repository's settings); no `/run/secrets`. Only then is its exit code 0 the sign-in in the volume (or a key the person chose to save there with `/login`, which is theirs).
3. **Then, and only then:** when that check says 0, Cirak stops binding the stored token and the seed, writes an audit line, and the stored secret is **deleted only after** that, through
   the profile store's own delete. A failed or missing sign-in keeps the stored token in use.
   **The copies go too**, in the same step and after the same check: each workspace's `<state>/<id>/claude/.credentials.json` (option B's seed, which the CLI may have refreshed in
   place) and the rendered token file in each workspace's `<state>/<id>/profile/` (option A). Each removal is an audit line naming the workspace, never the content.
   **The session history stays where it is**: `<state>/<id>/claude/projects/` is the very directory section 3 binds over the volume, so nothing moves; that directory's `history.jsonl` and other files stay in the
   host directory and are not copied into the volume, because Cirak puts no file in the volume.
4. **The console:** the profile page offers no Claude subscription token field for a new entry and no Claude Connect button; an existing stored one shows "in use until you sign in once"
   and its end date.
5. **The maintainer's host** has a stored token today that **ends on 26 January**. Until the maintainer signs in once, those jobs keep using it; the card says "sign in once before 26 January". If
   nobody has signed in by then, Claude jobs are refused with the sentence of section 5, as they would be for any ended login.

## 7. API keys

API keys **stay in the profiles**, write-only as today (D90), for the key owner's own authorised users (D185 (2)). ADR-044's one-run pass, where the Bridge puts a person's credential on
a request, is not used for Claude at all (D185: intermediation for a subscription, and the page does not clear it for keys).

## 8. What a run can still read (ADR-038 A9's worry)

A run in a workspace runs as the container's user, the same user `claude` runs as, so **anything the run executes can read `.credentials.json`** in the volume, as it can read today's
option B file or option A's environment. What stays: the egress allowlist bounds where it can send it; Claude's own deny rules (ADR-035 3.4) cover only Claude's tools; the `untrusted`
template gets no volume (DQ-CL-3). What the person is told, on the card: "Jobs in your workspaces run with your Claude sign-in, and what they run can read it. For code you do not trust,
use the untrusted template. `claude auth logout` ends the sign-in everywhere." A9's gateway option (a proxy that holds the token) is intermediation (P1) and is not built.

## 9. Design questions

- **DQ-CL-1 (where to sign in).** Recommended: both; the printed command first (no relay through Cirak), the workspace terminal as the convenience.
- **DQ-CL-2 (more than yes or no).** May Cirak read the date `loginExpiresAt`, and the field `authMethod` (`claude.ai` for a sign-in), from `claude auth status`? The date would warn
  before a login ends; `authMethod` would tell a sign-in from a key without the clean environment of section 6. Recommended: yes, those two fields only, later; the first slice reads the
  exit code only, in the clean environment.
- **DQ-CL-3 (the untrusted template).** Recommended: no volume in `untrusted` (it cannot run a Claude subscription job); an API key profile works there.
- **DQ-CL-4 (sharing across containers).** If the live steps of section 4 fail: one volume per workspace (recommended fallback) or a lock of our own around Claude in the container
  (not recommended: it is a change of the program's behaviour by wrapping).
- **DQ-CL-5 (earlier decisions).** D99 (logins obtained in the console, no terminal step) and ADR-038 A4's Claude Connect meet D185 (2). Recommended: D99 stays for GitHub and OpenCode and
  is narrowed for Claude to this record's one sign-in; A4's `claude` and `claude_login` accounts and the `cirak-cn-` helper for them leave (the desk has settled that A4's Claude Connect is not built as planned, and that ADR-042's
  token to a machine is dropped); PR #1867 (A9) keeps its layers and drops its gateway option.

## 10. Slices

| Slice | What | Test |
|---|---|---|
| CL1 | the volume in the create body of an owner's workspace, the `settings.json` and `projects/` binds on top, no `/volumes` route | the fake daemon: the body names exactly `cirak-claude-<owner>` at `/home/ws/.claude`; another owner's, a proxy or an `untrusted` body has none; the allowlist refuses `/volumes` |
| CL2 | the status: `claude auth status`, exit code only, before a job and for the card | the fake exec: 0, 1, an exec failure (read as not signed in); the output is never read (a test output with a token-shaped string is nowhere in logs or answers) |
| CL3 | the sign-in: the printed command and the terminal sentence on the card | a docs pin; the command names only the person's volume and the image |
| CL4 | the move: no new token field or Claude Connect, the check without `CLAUDE_CODE_OAUTH_TOKEN`, then stop binding, audit, delete | the order is pinned: no delete while the check is not 0; a failed check keeps the token |
| CL5 | the maintainer's live run of section 4 | the result, recorded in this record |

## 11. Limitations of this record

- Nothing was run: no daemon, no `claude`, no sign-in. P8 and the one-time code of section 5 are **UNVERIFIED**.
- The code was read only as far as section 2 needs; the full D90 check is the other chat's (D185).
- The pages were read on one day through a fetch tool; the length of an access token's life is not on them.
