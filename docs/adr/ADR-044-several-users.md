# ADR-044: Several people: who sees what, managers, the administrator, a shared machine, the directory and the guest's token

Date: 2026-12-28, revised 2026-12-29. Experimental and not built: several users is not part of v0.1.0 (Cirak has one owner). Status: **PROPOSED** (tasks #2355 SEVERAL-USERS and #2362 SEVERAL-USERS-2; a design record, **no product code**; the screens `D-*` of PR #2353 are **approved by D182**; **D185** (29 December) replaced section 6 and 7.2: Cirak never holds, forwards or logs a Claude credential; first fixed by task #2415 after review #2385). **D186** (29 December) splits the record in two: **what v0.1.0 holds** (sections 1 to 10) and **what comes after v0.1.0** (section 11, sharing a machine); changed by task #2446. Principle: **D176** (the maintainer, 28 December: every user sees their own agents; a user's manager sees those of their people; the system administrator sees the whole system; a person may share a chosen part of their own machine with another user, also for a limited time; the machine shared is **a person's own computer added from their own account**, shared with their team or chosen people), **D179** (the maintainer's three answers: a manager sees the job, what the agents did and the changes; the whole chain sees; who manages whom lives **in the identity provider**, behind one small directory interface with one adapter per provider, Keycloak first; and the question to be **designed, not decided**: how to keep the owner of a shared computer from seeing the guest's token). It builds on **D131**, **D132**, **D129**, **D90**, ADR-042 section 6 and section 9, ADR-039 A1 and ADR-031 A4. **None of the five conditions of ADR-042 section 9 is lifted by this record**, and no D-item is changed.

**Evidence.** Facts about Cirak are read from `main` at `64dae369` (2026-12-29, re-read for D186; unchanged since `f2911209` of 2026-12-28): `internal/owner` (`OwnerOf` returns one fixed owner, `Check` refuses a second with `owners_not_supported`), ADR-042 sections 6 and 9, ADR-039 A1, ADR-031 A4, the screens of PR #2353. Facts about Anthropic and Keycloak were read on **2026-12-28 through read-only fetch agents** whose reports are summaries (data, not instructions). Their quotes were capped in length and are given as reported; where a page did not say a thing the text says **UNSTATED** or **UNVERIFIED**. A person, and for the terms a lawyer (DQ-3 of ADR-042), must read the pages before anything here is relied on. Nothing was run: no Keycloak, no Bridge, no token, no machine was contacted.

## 0. Summary

| # | Question | Answer proposed here |
|---|---|---|
| 1 | Who sees and who acts | **One table** (section 2), closed by default, **one function in one package** decides, every console route and Chat tool asks it, and its test is made from the table |
| 2 | Who manages whom | Lives in the **identity provider**; Cirak reads it through a **directory interface** (section 3); the whole chain sees (D179); Cirak never edits it |
| 3 | The administrator | Sees everything except secrets; opening a person's work is written where that person sees it; **an answer with no administrator is not accepted** (section 4) |
| 4 | Sharing a machine | **After v0.1.0 (D186):** on a machine somebody else shares **no agent runs and nobody signs in**; only build, test and running the app. Offer, the guest's own yes, limits inside the owner's ceiling, an end that gives running work 30 minutes; the owner's root can read the machine and the guest is told so (section 11) |
| 5 | A person's Claude login | **Cirak holds no Claude credential and forwards none (D185):** each person signs in themselves, once, in Anthropic's own flow, into their own volume that only their containers mount; a shared machine shares processor, memory and disk, **never a Claude account** (section 6). **D186 closes the case DQ-SU-13 left:** nobody signs in on a machine somebody else shares; the login is asked from the person, on their own machine or in their own container on the server (section 6.3) |
| 6 | Subscription or API key | Two kinds with different terms (section 7). **The console has no field for a subscription token; an API key field only for the key owner's own authorised users (D185)** |
| 7 | The five conditions | How far built, and the order of the slices **v0.1.0 needs** (section 8.3): P0, P1, P2, P3, P6, P4, P7; sharing (P5) comes after v0.1.0 |
| 8 | What DQ-3 does not need | Cirak stores no subscription token at all (D185), so the design does not wait for a lawyer's reading of storing one (section 7.3) |

### 0.1 What v0.1.0 holds, and what comes after (D186)

**Principle (D186): nobody's token or API key goes to a machine somebody else shares; nobody uses another person's login.** Other people than the maintainer will use v0.1.0, so the several-people part comes **before** the release; the sharing part comes **after** it.

| Where | What runs | Whose login | When |
|---|---|---|---|
| a person's own machine | agent, build, test | their own, once per machine | **v0.1.0** |
| their own container on the server | agent, build, test | their own, once | **v0.1.0** |
| a machine somebody else shares | **build, test and running the app only; no agent** | **no login at all** | **after v0.1.0** |

- **For v0.1.0:** several people on the server, **each with their own container and their own sign-in**; managers (section 3); the administrator (section 4); each person's own machines (ADR-042: joining one's own machines stays in). The table of section 2, sections 3, 4, 6 and 7, and the slices of 8.3 are this part.
- **After v0.1.0:** sharing a machine (section 11: its offer, its rows, its table, its slice P5, DQ-SU-6 and DQ-SU-11 of section 9). D176 and the approved screen `D-Share` come after v0.1.0, and D180's "all before v0.1.0" no longer covers **using another person's machine**. The work that is open **before sharing can be built** is named in 11.5: **file sync** (the guest's files to the shared machine and back) and **remote commands** (a build or a test started on it, its output and its end).

## 1. Where this stands today

- **One owner.** `internal/owner` is the seam of ADR-042 M0: `Fixed = "default"`, `OwnerOf(string)` returns it for any subject, `Check` refuses a stored second owner with the closed reason `owners_not_supported`. Records store `owner` only when it is not the fixed one, so no release writes it yet.
- **One person at the console.** `console.allowed_identities` holds one person (D43). A person has a list of identities `(iss, sub)` (ADR-031 A4 section 3); GitHub's is the numeric id.
- **Grants have an owner** (ADR-039 A1 section 1, PROPOSED): the principal of a `/mcp` request is the grant's owner and nothing in the request can change it.
- **Secrets belong to one owner**: a grant of a profile to a machine names a profile of the same owner (ADR-042 section 6); secrets are write-only (D90).
- **Keycloak is the first provider**; Shyntr is not running and its answers are UNSTATED (ADR-031 A4 sections 5 and 8).

## 2. Who sees and who acts (task item 1)

Four relations to a thing for v0.1.0 (the machine's owner and a guest of a share are the relations of section 11), **decided per request** from the person's identity and the directory (section 3), never from anything the request says about itself:

- **its owner**: the person whose agent, job or machine it is;
- **their manager**: any person above the owner in the chain (D179 answer 2), at any level;
- **the administrator**;
- **anyone else**.

Words in a cell: `yes` the person may; `logged` may, and **a line is written in the owner's history** ("Elif Demir looked at Hopper's steps, 28 Dec 14:03", shown in the History of the owner and counted on the Team page); `told` Cirak shows the person nothing, **but with root on that machine they can read it, and the guest is told that before saying yes** (section 11.4; used only by the table of section 11); `write` may set and replace, never read (D90); `no`.

<!-- who-table:begin -->
| row | its owner | their manager | the administrator | anyone else |
|---|---|---|---|---|
| see: state | yes | yes | yes | no |
| see: job | yes | yes | yes | no |
| see: conversation | yes | logged | logged | no |
| see: changes | yes | logged | logged | no |
| see: results | yes | yes | yes | no |
| see: secrets | write | no | no | no |
| see: limits | yes | yes | yes | no |
| see: machines | yes | no | yes | no |
| act: stop an agent | yes | no | logged | no |
| act: send a message to an agent | yes | no | no | no |
| act: merge | yes | no | no | no |
| act: start an agent | yes | no | no | no |
| act: remove a project | yes | no | no | no |
| act: set a person's share of the server | no | no | yes | no |
| act: change who manages whom | no | no | no | no |
<!-- who-table:end -->

How to read it:

- **state** is that an agent exists, its name, project, working or idle, its memory. **job** is **the title only** (a few plain words, at most 80 signs, ADR-045): the title is what the History and the lists show. **conversation** is **everything the person typed, the task text included**, what the agent did (the steps of the transcript, ADR-041) and **the agent's final answer**: so a manager or an administrator who reads the task text or the final answer is `logged` (review #2385 P2-1). **changes** are the diff and the branch. **results** are the pull request as it stands on GitHub (a link and its state), nothing the agent said.
- **The rows about a share** (review #2385 P2-2) are **not in this table**: sharing comes after v0.1.0 (D186) and its rows, with the machine's owner and the guest as columns, are the table of section 11.3.
- A **manager looks, the person decides** (screen `D-Watch`: "You are looking. Ayşe decides."). A manager never stops, writes to, merges or starts an agent of somebody else. An **administrator may stop** (a runaway on a shared server) and it is `logged`. **Merging** is done with the owner's own GitHub login, so nobody else can.
- **Secrets** are shown to nobody, the owner included: they set and replace them (D90), and the administrator does not see them either (screen `D-People`: "Logins and tokens are shown to nobody, you included").
- **The share of the server** (D129, D131) is the administrator's to set; the person sets the limits **of their projects inside their share** and inside the template's ceiling (D129).
- **Who manages whom** is `no` for everybody in Cirak: it is the identity provider's (section 3). A screen that seems to change it is a link to the provider.
- **Closed by default.** A thing, a row or a person that this table does not name is `no`. A new tool, route or page **does not exist for several people** until a row for it is added here and in the test.
- **One rule, one place.** The slice P1 (section 8) makes one function, `access.Allow(person, relation, row)`, in one package. **Every** console route and **every** Chat tool asks it and nobody decides alone; `relation` is computed **once per request** by the directory (section 3) and the owner check (`owner.OwnerOf`, then the person's id instead of the constant). Its test is table-driven **from this table**: the test of this record already parses the table and holds the rules above (only the owner acts on an agent; a secret is never read; the column of anyone else is all `no`; an opening by a manager or an administrator is `logged`; "change who manages whom" is all `no`). A mutant that flips one cell must be killed.
- **Lists are filtered, not refused.** A person's list of agents holds what the table lets them see; a request for an id they may not see answers as if it did not exist (no `403` that confirms it).

## 3. The directory and the manager relation (task items 2; #2362 item 1; D179)

### 3.1 The interface

Who a person is, who their managers are, who reports to them and who administers is **the identity provider's truth, never Cirak's own** (D179 answer 3). Cirak holds **one small interface** and **one adapter per provider**; nothing Keycloak-specific lives outside the Keycloak adapter. Proposed shape (a sketch for review, not code):

```
Directory
  Person(ctx, iss, sub)      -> Person{Sub, Name, Active}          // who this login is; Active false = gone
  Chain(ctx, sub)            -> []sub                              // managers, nearest first, whole chain, loops cut
  Reports(ctx, sub)          -> []sub                              // everybody below, all levels
  Administrators(ctx)        -> []sub                              // never empty (section 4)
errors: ErrUnavailable (cannot be reached), ErrUnknown (no such person)
```

The adapter returns **the provider's own ids** (`sub`), never Cirak's: **Cirak's own stable person id** is kept by the core with the `(iss, sub)` list of ADR-031 A4, and **the core maps** a `sub` to it (a person who never signed in, or a new report, has a `sub` and no Cirak id yet, and the core makes one when they first appear). So the adapter never calls back into the core, a provider change keeps the person's agents, and the rule "nothing outside the adapter" holds in both directions. The adapter maps the provider's words to these four calls and **nothing else**. There is **no `Revision` call** (review #2385 P3-4): Keycloak has no change number over users and groups, and a reading of everything to make one costs what the read costs; the whole cache is the 60 seconds of section 3.3.

**A directory is needed for managers.** `Chain`, `Reports` and `Administrators` are about **other** people, and a token carries only the signed-in person's own claims. So **several people with managers need a provider that exposes its directory** (an admin API, SCIM or LDAP). A provider that gives only claims (plain OIDC, Shyntr until a real instance shows an API) supports **one person per sign-in and the administrator named in the configuration** (the claims-only fallback of the rule in section 4, with the same "never empty" rule; the static directory of DQ-SU-14 is its alternative): **no manager sees anyone**, and the People page says so in these words ("This provider gives no list of people, so no one sees another's work; the administrator is the one named in the configuration"). An honest fallback is a **configured static directory** (a file the administrator keeps, read like a provider: `Person`, `Chain`, `Reports`, `Administrators`), proposed in DQ-SU-14; it is not a way to pretend a claims-only provider has a chain.

**Who holds the provider holds Cirak (review #2385 P3-1).** The identity provider's administrator can add themselves to `cirak-admin` or set any `manager`, so **the provider's administrators are Cirak's administrators**: the same trust as today's one server whose operator holds every secret (section 6.2). The Keycloak adapter therefore **refuses to start** unless the attribute `manager` and the administrator group are **not editable by the user** (user-profile permissions: read-only for the user, writable by the administrator only): otherwise a person names their own manager.

### 3.2 Where the manager is kept

- **Whole chain, nearest first, no cycles.** The whole chain sees (D179 answer 2). The adapter returns the chain; the core **cuts it at a loop and at depth 8**: **a manager nine levels above a person does not see them**, and the People page says "chain cut at 8 levels" for each person whose chain was cut (the depth is a setting of the People page, `directory.max_depth`, default 8, so a deep company raises it with the number in front of it). A loop (A manages B manages A) gives **no one** sight through the loop (fail closed) and the People page tells the administrator "loop between A and B". A person **without a manager** is seen by themselves and the administrator only.
- **In Keycloak (first adapter), proposed:** a user attribute `manager` holding the manager's `sub`, and a group `cirak-admin` for administrators. A group tree per team is the other way (DQ-SU-1). The adapter reads it through the **Admin REST API with a service account** that holds the realm-management roles to read users and groups only; the documentation says `view-users` lets "A realm administrator can view all users and groups in the realm." and `query-groups` "can see the Groups section in administration console and can search for groups in the realm." (Keycloak server administration guide, version 26.8.4, read 2026-12-28; the page shows no date). **UNVERIFIED:** that those roles alone are enough to read a user's custom attribute and a group's members (the endpoint paths `GET /admin/realms/{realm}/users/{id}/groups` and `.../groups/{id}/members` and the REST reference page were not retrieved: the reference returned 404 and the long page was truncated); that a service account can hold exactly those roles and no more (the page lists them as client roles of `realm-management`, and says "Having an admin role is not enough on its own to call the Admin REST API." and that the client needs the `kc-admin-api` client scope). **A worker with a Keycloak must check both before slice P0 is accepted** (L0 of ADR-031 A4 already runs a temporary official Keycloak in CI).
- **Claims versus the admin API.**

| | Claims in the token (`groups`, a `manager` mapper) | Admin REST API (service account) |
|---|---|---|
| Rights Cirak needs | none beyond the login | a service account with read roles; a secret to keep (write-only, D90) |
| How fast a change shows | **at the next token or sign-in**; a token already issued says what it said ("Outstanding tokens must expire naturally.", Keycloak guide) | at the next directory read (Cirak's cache, section 3.3) |
| A person who left | their token lives until it ends; their session ends only when the provider's session does | `Active=false` at the next read |
| Provider is down | Cirak has the claims of the signed-in session | `ErrUnavailable` |
| Fits a plain OIDC provider | **only for the signed-in person's own identity; it cannot give a manager's reports** | needs the provider's own API (the custom adapter) |

  **Rule: the token says who the person is (`iss`, `sub`) and nothing about rights.** Manager, chain and administrator come from the directory read, never from a claim of an old token. A **claims-only provider** (no API) gives **no chain and no list of administrators** (section 3.1): its freshness for the one person who signs in is the age of the session, so the sign-in is **re-asked every hour** (`max_age`), said on the People page. The Keycloak adapter uses the API.
- **Shyntr, plain OIDC and a custom HTTP provider.** Shyntr: its `max_age`, `prompt=login`, `auth_time` and any admin API are UNSTATED (ADR-031 A4); until a real instance shows an API it is a claims-only provider (above): **one person per sign-in, no managers**. Plain OIDC: the same. A custom provider: a small HTTP adapter against a documented JSON shape (`GET /people/{sub}`, `/people/{sub}/chain`, `/people/{sub}/reports`, `/administrators`); a company with its own staff directory writes that one adapter. **Changes happen only inside `internal/directory/<adapter>`.** A test makes the rule hold: no file outside an adapter's directory may import it or contain the provider's name (slice P0).

### 3.3 How fast a change takes effect, and when the provider is down

- The core **asks the directory for each request class and caches the answer for at most 60 seconds** (the cache's age, not a revision number). A person removed from the provider is `Active=false` for Cirak within about a minute, and **every view of their people and every grant of theirs stops** then (their running agents are stopped by the administrator or by a rule: DQ-SU-12). A manager who changes: the old manager loses sight within the same minute.
- **When the directory cannot be reached** (`ErrUnavailable`): **fail closed for others' work.** A manager sees only their own work, an administrator sees only their own and **sees the notice** "The directory cannot be reached; you see your own work." **No view of another person's work is served from an answer older than 60 seconds** (the minute of the cache is the only age that is accepted; review #2385 P3-2), and none at all once the directory has failed. **Own work continues:** agents run, the person sees and drives their own, because their own-ness comes from the signed-in identity and Cirak's own person record, not from a fresh read.
- The shell and the admin socket of the operator (ADR-020, ADR-031) are **not changed**: a person with the shell as the Bridge user keeps the break-glass of today (DQ-SU-12).

### 3.4 What the manager sees and how the person knows

A manager sees, for each person below, their state, job, results, and with a `logged` line the conversation and the changes (section 2). The Team page says, as the screen `D-Team` does, "They see your name on this list too", and each person's History lists **who looked at what and when**. A person is told **in the console** when their manager changes (a line), because the provider changed it, not Cirak.

## 4. The administrator (task item 3)

- Sees every agent, job, result and every number of the system, **no secret** (section 2). **Opening a person's work is written where that person sees it** (`logged`). The count of such openings is on the People page.
- **Administrators come from the directory** (`Administrators`), not from Cirak's own list. **A provider with no directory (a claims-only one) has no such call: the administrator is then the one named in the configuration (section 3.1), under the same "never empty" rule below, or the static directory of DQ-SU-14.** **The first administrator is the person that exists today** (owner `default`), **and only that person**: the record of today is bound by the guarded path of ADR-031 A4 to the `(iss, sub)` that is **already in `console.allowed_identities` (D43)**, and **no other first sign-in binds, whoever signs in first**, even through a provider that anyone can register at (GitHub today): a sign-in whose identity is not on that list is a stranger and gets nothing (review #2385 P2-6). That person is administrator **until the directory names others**.
- **Nobody can remove the last administrator.** Cirak cannot remove anyone (the provider does); so the rule is: **an answer of the directory that names no administrator is not accepted.** Cirak keeps the previous set (the last administrator stays), **writes a warning** on the People page and an audit line, and refuses to leave several-user mode with nobody who can administer. A start with no administrator in the first read is refused with a closed reason.
- The administrator **sets the share of the server per person** (D129, D131; screen `D-People`), invites and removes people **through the provider** (a link), and sees whether a person has a machine.

## 5. Sharing a machine: moved

Sharing a machine comes **after v0.1.0** (D186) and is section 11. The number is kept so that the references of the reviews (#2385, #2435) still find their place.

## 6. A person's Claude login (#2362 item 2; D179 question; **replaced by D185 and widened by D186, 29 December**)

**What this section said before D185 and why it is gone.** An earlier text of this record put a one-run **pass** in the guest's container and had the Bridge swap it for the guest's real credential on each request. **D185 drops that for Claude:** the page behind it says developers "may not collect, store, or intermediate Claude.ai credentials or session tokens", and a gateway that adds a person's credential to a request is intermediation (the page forbids it for subscriptions and does not clear it for keys). So **there is no pass, no gateway listener, no per-pass budget and no `ANTHROPIC_BASE_URL` pointing at the Bridge for Claude** (review #2385 P2-4, P3-6 are closed by removal; DQ-SU-8 is withdrawn).

### 6.1 The rule (D185, the maintainer's words, in shortened form)

1. **Every person has their own lasting `CLAUDE_CONFIG_DIR` volume.** They run `claude auth login` **once**, in Anthropic's own flow; the volume is mounted **only into that person's containers**. **Cirak does not read, copy or log the token.**
2. **The console has no field for a Claude subscription token.** An API key field may stay, **only for the key owner's own authorised users** (the page names "an API key in a development environment, secrets manager, or machine image" and "for use by the customer's own authorised users").
3. **Sharing a machine shares processor, memory and disk, never a Claude account.**
4. The image installs the `claude` program **unmodified** and closes none of its ways to sign in. "Runs Claude Code" as plain text is allowed; no logo.

**What follows for this record:** the Bridge **never holds, forwards, swaps or logs a Claude credential**, so **Cirak itself holds none** of a guest's credential: the Bridge's host is not a place where Cirak keeps one (the item 2 of the old section 6.2 goes with the pass). What the operator's root could still reach on the server's own disk is said in 6.2; a guest's agent that needs Claude uses the guest's own volume, on the machine where it runs.

### 6.2 What D185 left, and how D186 closes it

D185 left one case: **a guest's agent runs on another person's computer** (a share), the guest's volume lives on that computer, and its owner, with root, could reach the login. **D186 closes it by removing the case:** on a machine somebody else shares **no agent runs and nobody signs in** (section 11), so there is no guest login on a borrowed computer and **DQ-SU-13 is answered: no**. The sentence-gate of the earlier recommendation (A) and the "do not use that machine for Claude" fallback (B) are both gone; what is left of the machine's owner reading the guest's files is section 11.4.

- **The server's own containers** (a second person's agents on the server, slice P4): the person's own volume on the server, signed in by them; the operator of the server holds the host and could reach it with root, **which is the same trust as today** (one server whose operator holds every secret, D90) and said here so nobody thinks otherwise. D185 forbids Cirak reading or logging it, not the operator's root existing.

### 6.3 What was considered and is left out

- **Confidential computing with attestation** (a machine that proves its memory is closed to its owner): the only way to keep a login from a machine's owner. **Not for the first machines**: a Mac and a Windows PC (D131) offer no such mode, and the proof's own chain is UNVERIFIED here. Written down so it is not forgotten.
- **The machine owner's own account paying for the guest's work:** "make your Account available to anyone else" (section 7). **Not recommended, and D185 item 3 forbids sharing an account.**
- **The pass through the Bridge** (the earlier design): dropped by D185 for Claude, above; and D186's principle (no token or key goes to a machine somebody else shares) leaves no place for it. Nothing here builds it.

### 6.4 How the login is asked, in v0.1.0 (D186 items 1 to 6)

The login is asked **from the person**, never from a store of Cirak. Proposed as D186 states it:

1. **No login of theirs on a machine:** the first container there shows **"This machine needs your sign-in"**; for a job started from Chat, Chat gives the link and **the job waits**.
2. **Claude subscription:** Anthropic's own link, **no token box in the console**; the unmodified `claude` in the container finishes it. A code that passes a terminal is **not stored or logged** by Cirak.
3. **API keys** (DeepSeek, OpenRouter and so on): typed in the console, **passed on to that machine, not stored or logged by Cirak**. D186 **replaces D90's store of keys and tokens for harness logins**: the "write-only" of section 2 is then the console's field that forgets what it sent.
4. It is written into a **lasting volume of that person on that machine**; their later containers there use it without asking; **another person there is asked for their own**.
5. **The same for Claude Code and OpenCode.**
6. **The maintainer's keys are never another person's default.**

Where a machine is the server, the volume is the person's own volume of 6.1; where it is a person's own computer, it is on that computer. Nothing here sends a credential to a machine of another person (D186 principle).

## 7. Two kinds of credential and what the terms say (#2362 item 3)

The Claude login, the API key and the rule of D185 depend on words by Anthropic. **I quote what the fetch agent reported on 2026-12-28; I did not read the pages myself and the help-centre article was not fetched. This is not a legal reading** (DQ-3 of ADR-042 stays the maintainer's).

### 7.1 What the pages say

**Consumer Terms** (anthropic.com/legal/consumer-terms, "Effective Oct 8, 2025"):
- "You may not share your Account login information, Anthropic API key, or Account credentials with anyone else …" and "…or make your Account available to anyone else." (section 2)
- "to access the Services through automated or non-human means, whether through a bot, script, or otherwise." with the exception "Except when you are accessing our Services via an Anthropic API Key or where we otherwise explicitly permit it" (section 3, item 7).

**Claude Code legal and compliance** (code.claude.com/docs/en/legal-and-compliance, no date on the page):
- "OAuth authentication is intended exclusively for purchasers of Claude Free, Pro, Max, Ultra, Team, and Enterprise…" and "is designed to support ordinary use of Claude Code and other native Anthropic applications."
- "Anthropic does not permit third-party developers to offer Claude.ai login into their own applications," and "or to route requests through Free, Pro, Max, or Ultra plan credentials on behalf of their users."
- "developers may not collect, store, or intermediate Claude.ai credentials or session tokens" and "sign-in to a Claude account must complete through Anthropic's own flow."
- "Nor does it prevent an end user from signing in to the unmodified Claude Code binary with their own Claude subscription"; "The Claude Code binary must not be modified."
- "Customers may not pay for, resell, or intermediate Claude usage on their end users' behalf." The permitted use named: "configuring an API key in a development environment, secrets manager, or machine image" and "for use by the customer's own authorized users".
- Developers building products "should use API key authentication through Claude Console or a supported cloud provider."

**Acceptable Use Policy** (anthropic.com/legal/aup, shown as "Effective Dec 8, 2026"): "Resell, proxy, or otherwise provide access to Claude through unauthorized means," and "including services that route requests through consumer subscriptions or misrepresent the product or client being used". (two reported fragments of one clause.)

**Commercial Terms** (anthropic.com/legal/commercial-terms, "Effective Jun 17, 2025"): "Anthropic gives Customer permission to use the Services, including to power products and services Customer makes available" (A.1); "Customer is responsible for all activity under its account." (D.5). Sharing a login, gateways, other people's machines: **NOT FOUND**.

**Claude Code authentication and gateway pages** (no dates): the gateway method (`ANTHROPIC_BASE_URL` and `ANTHROPIC_AUTH_TOKEN`; no longer used by this record, section 6); "For CI pipelines, scripts, or other environments where interactive browser login isn't available," then "generate a one-year OAuth token with claude setup-token"; "This token authenticates with your Claude subscription"; the page `llm-gateway-connect` says "Don't put the credential in a project's .claude/settings.json." Other people's machines or a shared machine: **NOT FOUND** on any page.

### 7.2 The two kinds, answered

Words in the cells are the pages' own limits: **"not prohibited by the pages read"** means that no sentence of the pages read forbids it; it does **not** mean that Anthropic allows it (review #2385 P2-5: nothing in this record says "allowed" about a use the pages do not name). Which terms govern an API key from the Console is the **Commercial Terms** ("Customer is responsible for all activity under its account", D.5): section 2 of the Consumer Terms is cited against sharing a key but those terms are not the ones that govern a Console key (review #2385 P3-7).

| | API key (the key owner's own authorised users, D185 item 2) | claude.ai subscription (own login, own volume, D185 item 1) |
|---|---|---|
| **A person's own** credential used for **that person's** runs, on a machine of theirs | **Not prohibited by the pages read**: a key in "a development environment, secrets manager, or machine image" is the named use | **Not prevented**: "Nor does it prevent an end user from signing in to the unmodified Claude Code binary with their own Claude subscription"; Cirak reads none of it (D185 1). That sentence is about **signing in**; whether a Cirak that **starts** the unmodified binary in a person's volume is "operating" it is **NOT FOUND** on the pages read, and stays DQ-3 of ADR-042 |
| Credential on a **shared machine of another person** | **None (D186): no key and no login goes to a machine somebody else shares**, and no agent runs there (ADR-042 section 6 already says a grant names a profile of the same owner) | **None (D186):** nobody signs in on a borrowed computer, so the question "a login typed on a borrowed computer" does not arise; "make your Account available to anyone else" is what D186's principle keeps Cirak from doing (D185 3) |
| **One operator's** credential used by **many persons** | **Unanswered**; the sentence "Customers may not pay for, resell, or intermediate Claude usage on their end users' behalf" speaks to it; "the customer's own authorized users" is **unanswered by the pages**. **A lawyer's reading** | **Prohibited** by D185 item 3 (never a shared Claude account) and by the pages ("share your Account login information") |
| Cirak **stores** several persons' credentials on one server | **Cirak stores none for others** after D185 and D186 (the console has no subscription field; a key is typed, passed to the machine and **not stored or logged by Cirak**, section 6.4) | **Cirak stores no subscription token at all (D185)**, so "collect, store, or intermediate Claude.ai credentials or session tokens" is not met by Cirak |

**Rule, stated plainly: Cirak places no Claude credential on any machine and keeps none (D185).** A person signs in themselves, in Anthropic's flow, into their own volume. What stays open is only the first row's "operating" question (DQ-3 of ADR-042); the case of a login typed on another person's computer is closed by D186 (section 6.2).

### 7.3 What the several-people slices wait for, and what they do not (after D185)

DQ-3 (ADR-042) is a lawyer's reading before a second person's token is stored. After D185 **Cirak stores no Claude subscription token at all**, so the several-people slices do not wait for that reading **for storing**. This record **avoids storing another person's subscription token; it does not remove the lawyer's reading of Cirak *driving* the unmodified binary on a person's behalf, or of one operator's API key for many persons** (review #2385 P2-5); the borrowed computer is gone with D186. The maintainer can answer those later and the slices P0 to P4, P6 and P7 still work, because none of them needs another person's Claude login anywhere but on that person's own machine or in their own container.

## 8. The five conditions, the order of slices, and isolation (task item 5)

### 8.1 How far each is built, on `main` at `64dae369`

| # | Condition (ADR-042 section 9) | State today | Needs |
|---|---|---|---|
| 1 | Isolation: one daemon user (or VM) per owner | **Not built.** One rootless daemon user (`cirak-ws`) holds every workspace | Slice P4 |
| 2 | Quota per owner (compute, disk, number, watermark) | **Not built** for owners; limits are per workspace and per project (D129) | Slice P4 |
| 3 | Identity: every request carries the person | **Partly:** the provider login exists (ADR-031 A4, `(iss, sub)`); grants have an owner (ADR-039 A1, **proposed**). `OwnerOf` is a **constant** | Slice P2 |
| 4 | Audit: `owner=` on every line, no cross-owner read | **Partly:** `owner=` is on lines (M0); no cross-owner filter exists because there is one owner | Slices P1, P3 |
| 5 | Secrets: a profile has one owner; a grant names a profile of the same owner | **Designed** (ADR-042 section 6), built for one owner; **no Claude token is a profile secret after D185** | Slice P2 |

### 8.2 Isolation between owners, and the memory of a second daemon

A second owner who works **on the server** needs their own rootless daemon user (or VM) with its own state directory, socket and egress network. **The memory cost per extra daemon is UNMEASURED** (daemon, container runtime, rootless helper and the egress proxy each hold memory; the server has 8 GB); this record **does not guess a number**. A measuring task must report the resident memory of one idle owner on this server before P4 starts, and P4's quota rule must count it as the **fixed cost of an owner**. The screen `D-People` already shows "the server has 1.2 GB of memory left".

**Recommendation (DQ-SU-7, answered by D186): v0.1.0 holds both:** the people's own machines (a person's own computer is **its own isolation**, their docker, ADR-042, so condition 1 holds by construction for work that runs there) **and** several people on the server, each in their own container (slice P4: it needs the isolation above, so it cannot wait). D186 says other people than the maintainer will use v0.1.0; so P4 comes before P7 and **the memory measurement below comes first**.

### 8.3 Slices, smallest first (each: RED first, mutants named, two independent security reviews as D144; none before ADR-042 M1 is live)

**v0.1.0 needs P0, P1, P2, P3, P6, P4 and P7, in this order** (D186: other people than the maintainer will use it). The measurement of the resident memory of one idle owner (8.2) is a task of its own that **runs in parallel from the start** and must report **before P4 starts**. Sharing a machine (P5) comes **after v0.1.0**.

| Order | Slice | What | Needs | Lifts nothing yet |
|---|---|---|---|---|
| 1 | **P0** | `internal/directory`: the interface, a fake, the Keycloak adapter against the temporary Keycloak of L0, the "no provider name outside an adapter" test | nothing | no user-visible change |
| 2 | **P1** | `internal/access`: `Allow` and its table-driven test from section 2; every console route and Chat tool asks it; lists filtered, ids hidden | nothing | closed by default; one person only |
| 3 | **P2** | People store: a person record per `(iss, sub)`, `OwnerOf` takes the person, a session carries the person, grants take the person as owner (ADR-039 A1). **Still refuses a second owner** | P0, P1 | |
| 4 | **P3** | Read-only views: Team (manager), People (administrator), `logged` lines in the History of the person | P0 to P2 | a second person may exist **on their own machine only** |
| 5 | **P6** | The login asked from the person (6.4): "This machine needs your sign-in", Anthropic's link and no token box, a key typed and passed on and not stored, the person's own lasting volume per machine (D185 item 1, D186 items 1 to 6); **no gateway, no pass** | P2 | condition 5 |
| 6 | **P4** | Isolation and quota: one daemon user per owner on the server, **each person's own container**, the share per person, the watermark; **the measured memory first** | P2, the measurement | conditions 1 and 2 |
| 7 | **P7** | **The maintainer's D-item** removes `owners_not_supported`, after a test shows each of the five | P0 to P4, P6 | all five |
| after v0.1.0 | **P5** | Sharing a machine: offer, yes, limits, end; build, test and running the app only (section 11) | P7, file sync, remote commands | |

`cirak config check` refuses several people until P7 (as ADR-042 section 9 says), **so P0 to P4 and P6 can be built and tested behind the refusal**.

## 9. DESIGN-QUESTIONs, in plain words

### DQ-SU-1: where the manager is kept in Keycloak
A user attribute `manager` holding the manager's `sub`, or one group per team. Recommendation: **the attribute**; a chain is then one read per level, a person has exactly one manager, and a group tree makes "the manager of the team" ambiguous when a team has two leads. The adapter hides it: a company with groups writes its own mapping.

### DQ-SU-2: how fast a change must reach Cirak
Recommendation: **at most 60 seconds**, by a cache of that age; a claims-only provider (no API) has its sign-in re-asked **every hour**. A shorter time costs the provider more requests; a longer one lets a departed person's manager keep sight.

### DQ-SU-3: does a manager's opening a person's steps and changes get written to that person?
Recommendation: **yes**, a line in the person's History for the **conversation and the changes**; the list of agents, state, job and results are not logged. It is how the person can trust that being looked at has a trace (screens `D-Team`, `D-People`).

### DQ-SU-4: may a manager stop an agent of their people?
Recommendation: **no.** "You are looking. Ayşe decides." The administrator may stop (logged), and the manager can ask the person or the administrator. A manager who may stop can also be wrong at the wrong moment.

### DQ-SU-5: is an administrator's opening of anyone's steps written to that person?
Recommendation: **yes**, as the screen `D-People` already says; the same word `logged`.

### DQ-SU-6: what "team" means for a share (**after v0.1.0**, section 11)
Recommendation: the people with the **same manager as the owner, and the owner's own reports**, **at the time of the offer**; **later joiners are offered, not added**, and a leaver loses the share within the minute of the next read. The other choices (the whole chain below the owner; a named list only) are one setting each.

### DQ-SU-7: the order, server share or own machines first (**answered by D186**)
Recommendation: **both in v0.1.0, in the order of 8.3.** (The earlier text said: own machines first, the server for a second person later, because a person's own computer is its own isolation and the cost of a second daemon is unmeasured.) **D186 changes it:** other people than the maintainer will use v0.1.0, so **both are in v0.1.0**; the order is the one of 8.3 (P0, P1, P2, P3, P6, P4, P7) and the memory measurement comes before P4. Only sharing a machine (P5) comes after.

### DQ-SU-8: the pass of the gateway: how long, how big (**withdrawn by D185**)
Recommendation: **none: the question is gone.** D185 drops the pass and the gateway for Claude (section 6), so there is no pass to size. It would come back only for another provider's key under a later D-item.

### DQ-SU-9: whose API key pays on a shared machine or on the server's share
Recommendation: **a key is only ever the key owner's, for the key owner's own authorised users (D185 item 2)**, typed in the console and **passed on to the machine, not stored or logged by Cirak (D186 item 3)**, and **never sent to another person's machine** (ADR-042 section 6, D186 principle). On a shared machine **no agent runs and no key or login is used** (D186), so there is no key the machine's owner or the operator pays for. The case "one operator's key for many persons" is **unanswered by the pages** and goes to the lawyer with DQ-3.

### DQ-SU-10: the subscription for several people
Recommendation: **D185 answers it: every person signs in themselves into their own volume; Cirak stores none** (section 6). **Keep DQ-3 with the maintainer** for the one question D185 does not close: whether Cirak starting the unmodified binary for a person is "operating" it (section 7.2, first row). The sentence "Customers may not pay for, resell, or intermediate Claude usage on their end users' behalf" and the AUP's "route requests through consumer subscriptions" are what the lawyer reads first. **I did not fetch the help-centre article on Claude Code with a Pro or Max plan**; a person should.

### DQ-SU-11: how the guest's files go back when a share ends (**after v0.1.0**, section 11)
Recommendation: **carry the workspace out as a bundle through the machine's link into the server's store before the machine drops it**, and show the guest where it is; if the machine cannot be reached, the files stay on it and the guest is told so (the owner can delete them, ADR-042 section 6). **UNVERIFIED**: needs a slice of its own.

### DQ-SU-12: the administrator when the directory is down, and a person who left with agents running
Recommendation: **the operator's shell and admin socket stay as they are** (no new break-glass in the console), the directory's `ErrUnavailable` shows administrators only their own work (fail closed), and an agent of a person who is `Active=false` is **stopped by Cirak after its running turn**, not killed, with a line the administrator sees. A person who left keeps their files for the period the administrator sets.

### DQ-SU-13: a guest's Claude login on another person's machine (**answered by D186: no**)
The case D185 left: a guest's agent runs on a share of another person's computer, the guest's volume is then on that computer, and its owner, with root, could reach the login. **D186 answers it:** on a machine somebody else shares **no agent runs and nobody signs in**; only build, test and running the app. The two ways of the earlier text, (A) a sign-in after a sentence and (B) no Claude on shared machines, are both dropped; what is left of B is a fact, not a choice: a person's agents that need Claude run on their own machines or in their own container on the server. Recommendation: **none to make; the maintainer's D186 stands.** What the owner of a shared machine can still read (the guest's code and build output, with root) is section 11.4, and its sentence stays on the guest's yes screen.

### DQ-SU-14: a configured static directory for a provider without an API
Recommendation: **yes, as the one honest fallback** (section 3.1): a file the administrator keeps, read through the same four calls, shown on the People page as "kept by hand" with its age, and refused when it names no administrator. The alternative, **no managers without a provider API**, is simpler and loses a small company with plain OIDC. It is the maintainer's.

## 10. What this record did not do

- It wrote **no code**: only a test of the document (`internal/releasecheck/adr044_several_users_test.go`) that parses the table of section 2 and holds its rules.
- It **ran nothing**: no Keycloak, no gateway, no Bridge, no real token. The Keycloak facts and the terms are from fetch-agent summaries of 2026-12-28; the REST reference of Keycloak was a 404, the long administration guide was truncated before the chapters on protocol mappers and events, and the Claude help-centre article was not fetched.
- It **writes D186 in** (task #2446): the split of v0.1.0 and after, the login asked from the person (6.4), DQ-SU-7 and DQ-SU-13 answered, the order of the slices; it did not decide D186 and changed no other D-item.
- It **decided no D-item** and lifted **none** of the five conditions. The screens `D-*` are **approved (D182)**; if they change, section 2's wording (not its rules) changes. **The pass, the gateway and the per-pass budget are not in this record any more (D185).**
- It **measured no memory** (section 8.2).

## 11. After v0.1.0: sharing a machine (task item 4; **D186**)

**Everything in this section comes after v0.1.0.** D186: on a machine somebody else shares **no agent runs and nobody signs in**; only **build, test and running the app**. D176 and the approved screen `D-Share` come after v0.1.0, and D180's "all before v0.1.0" no longer covers using another person's machine (joining one's own machines stays in v0.1.0). Nothing here is built, and nothing in sections 1 to 10 waits for it.

### 11.1 Whose machine, and with whom

The machine is **a person's own computer added from their own account** (ADR-042 pairing, M1.2), never the server (D176, second statement). The **owner of the machine** offers a part of it to **chosen people or to their team**. The server's share per person stays the administrator's (D129).

### 11.2 The steps

1. **Offer** (screen `D-Share`): who, **how much memory and how many CPUs the owner keeps** ("You keep 24 GB", "You keep 6"), **until when** (today, a date, "no end"). Written as a record owned by the machine's owner, `state=offered`.
2. **The guest's yes.** A guest sees: whose computer, how much, until when, and the plain sentence (11.4). **Nothing starts before their yes**. They may refuse, and they may **leave at any time** (a share ends the moment they say so). The screen's earlier words ("Her agents and their logins run on your computer") are **changed by D186**: no agent and no login run there.
3. **Active.** The machine is a place where the guest's **builds, tests and running of the app** run inside the limits of the share; the scheduler's rule of ADR-042 section 8 is the same everywhere: **a start over the share is refused with the numbers**. The owner's own use is **not preempted**: the owner keeps what they said they keep.
4. **The end** (by the time, by the owner pressing "End now", by the guest leaving, by a person leaving the provider, **or by the machine going away for good or being removed**: D181 makes that a normal event, ADR-042 A2 section 3, **proposed in PR #2393 and not yet on `main`**; the share is `ended` when the machine is removed, and the guest's files are on that computer until its owner deletes them, DQ-SU-11): **no new work starts; running work gets 30 minutes, then stops; the workspace's files go back to the guest** (`D-Share`). How the files go back is open (DQ-SU-11): the machine's link can carry the guest's workspace out as a bundle to the server's store before the machine drops it; **UNVERIFIED**, nothing of it is built.

### 11.3 Who sees and who acts on a share

The rows about a share, moved out of the table of section 2 by D186 (review #2385 P2-2): the share is a record **owned by the machine's owner**. The **guest** (the person whose build runs there) says yes or no and may **leave at any time**; only the machine's owner **ends** it for the others, and the end by the guest is the row `leave`. A guest sees the share's terms (whose computer, how much, until when, the sentence of 11.4) and nothing of the owner's own work. **No agent runs on a shared machine**, so the row for starting one is `no` for everybody. The words are those of section 2; `told` means Cirak shows nothing, **but with root they can read it** (11.4). A thing or a person this table does not name is `no`.

<!-- share-table:begin -->
| row | the machine's owner | a guest of the share | anyone else |
|---|---|---|---|
| see: state and job of a build or test there | yes | yes | no |
| see: the guest's files and output on the machine | told | yes | no |
| see: a share and its terms | yes | yes | no |
| act: share one's own machine | yes | no | no |
| act: accept or refuse a share offered to oneself | no | yes | no |
| act: leave a share | no | yes | no |
| act: end a share | yes | no | no |
| act: start an agent on a shared machine | no | no | no |
<!-- share-table:end -->

### 11.4 What the owner of the machine can see, said plainly

Cirak shows the owner of a machine the **state and job** of what runs there and **nothing else** (11.3). **But the owner is the administrator of that computer**: with root they can read the guest's code, the workspace's files and the output of a build, and a process's memory. No Claude login and no key of the guest is there (D186), so they cannot reach one. Cirak **cannot prevent the rest**; it can only **say it**. The guest's yes screen says it in these words, with no softening: "This is somebody else's computer. The owner can read your code and what your build prints while it runs here." A guest who does not want that **says no**, and their work runs only on the server or on their own computers.

### 11.5 What is open before sharing can be built

D186 names two pieces that do not exist and that sharing needs:

- **File sync:** the guest's workspace files to the shared machine and back (the bundle of DQ-SU-11 is one way; the machine's link of ADR-042 carries commands, not files).
- **Remote commands:** a build or a test started on the shared machine by the Bridge, with its output and its end, **without an agent and without a login**.

Both are **open** and are the maintainer's to schedule; this record decides neither.

### 11.6 Team, late joiners, the owner's ceiling

- **Team** is read from the directory (section 3). **Recommendation (DQ-SU-6):** the people who report to the same manager as the owner and the owner's own reports, **at the time of the offer**; a person who joins the team **later is offered**, never added silently, and says their own yes; a person who leaves the team (or the provider) loses the share **at the next directory read** (within the minute of section 3.3).
- **Limits per guest** are the owner's: a guest's share is never above what the owner offered; the sum of guests is never above what is offered. The server cannot raise it. The **owner's ceiling** (what they keep) is a hard bound for the scheduler, in the machine's own accounting (ADR-042 section 8), **and the machine agent enforces it with the container's memory and CPU limit** (D129), not only the scheduler.
- **Share records have an owner and an audit line** (`owner=`, ADR-042 section 9): who offered, who said yes, when it ended and why.

### 11.7 The slice

**P5** (after v0.1.0, section 8.3): offer, yes, limits, end; build, test and running the app only. It needs P7 (several people exist), file sync and remote commands (11.5). DQ-SU-6, DQ-SU-11 and DQ-SU-13 (answered) are about it.

## 12. As built: SEVERAL-USERS-P0 (task #2500), the owner on every record and `access.Allow`

**Status: built in its PR, draft.** This is the work of section 8.3's **P1** (`internal/access`: `Allow`, every route and tool asks it) with the part of **P2** that needs no person store (the owner on every record). The task called it P0 because the directory (section 8.3's P0) is not needed by it: nothing here reads a directory.

- **`internal/access`** holds the table of section 2 as code (`Allow(relation, row)`), **closed by default**: a row, a relation, a tool or a route that nothing names is refused. Its test **parses the table of this record** and compares every cell; a flipped cell, an open unknown tool or route, an unbounded relation are killed mutants. `Check`/`Visible`/`Filter` give the "as if it did not exist" answer (`ErrNotFound`) and filter lists.
- **Today** there is one person (`owner.Fixed`), who owns everything and is the administrator (section 4), so every answer is the one of before. A second person stays refused: `internal/owner` still answers `owners_not_supported`, and the gate and the tool server refuse a person who owns nothing (the tests make a second person with a variable).
- **Every Chat tool** goes through one check in `Server.call`: a tool in neither `access.ToolRows` nor `access.OpenTools` does not exist. **No tool is open** (R2509-A P1-1): `list_catalog` and `get_harness_capabilities` show sessions and are `see: state`, as are `/catalog` and `/api/state/catalog`; only `/health`, the sign-in routes and the static assets are open. `/history` is `see: job` (D189). A test reads the source for every registered tool and fails for one the table does not name (and for a row naming a tool that is not registered). `list_projects` is the **only list filtered per record** today (the tool check itself asks about a thing of the fixed owner, so a second person is refused every other tool as a whole); `list_sessions`, `find_sessions`, the executions, the workspaces and the audit lines take the owner with the people store (P2, R2509-A P2-2, P3-3). **`logged` is refused** until a slice writes the line it promises (R2509-A P2-1): `Check`, `Visible` and the route checks treat it as no, `Allow` still returns the table's cell.
- **Every console route** goes through one check in the gate (`RouteAllowed` for a read, `WriteAllowed` for a POST, and the code surface). The tables name the exact routes, the templates the prefix matchers build and the write templates; a test lists them from the gate and fails for a route the table lacks or a table entry the gate lacks.
- **The owner on records.** Projects, workspaces, sessions, history, profiles and machines already carried `owner` (ADR-042 M0); the **publication record** (`published.json`, which is also what an agent's branch and its pull request are) now has it too: stored only when not the fixed owner (so the file is byte-identical), and a second owner is refused at load. An **agent** is a directory in a workspace and has its workspace's owner. **The merge requests** of ADR-022 A4 (PR #2498, not on `main` yet) need the same field when that PR merges: the first person to touch it adds `owner` to `AskRecord` with `owner.Stored`/`Check`.
- **What the table does not say, and the code chose the strictest row for** (DESIGN-QUESTIONs): **DQ-P0-1** archive, unarchive, close and delete of a session have no row: they use "act: start an agent" (owner only). **DQ-P0-2** "set the limits of one's own projects" (section 2: the person sets them inside their share) has no row: the limits route uses "act: set a person's share", which today's one person holds as the administrator; with several people the owner's own limits need a row. The publishing routes use "act: merge"; the settings pages "see: limits"; the profile and secret routes "act: start an agent" and "see: secrets" (write only).
- **Not done here** (the next slices, with their size): **per-record checks on a tool's target** (a `send_prompt` to a session of somebody else is refused by the record's owner, not only by the person): the sessions and executions need a person on them, which is **P2** (the people store; **M**, about 3 days). **The directory and managers** (section 8.3's P0): **M**, about 3 days, with a Keycloak. **P3** read-only views (Team, People, the `logged` lines): **M**. **P6** the login asked from the person: **M**. **P4** one daemon per owner on the server: **L**, after the memory measurement. **P7** the maintainer's D-item. The `logged` verdict is returned by `Check` but nothing writes the line yet (it needs the History's person, P2/P3): until then no second person can reach it.

## 13. As built: SEVERAL-USERS-P2, part 1 (task #2612), the owner on what is made

**Status: built in its PR, draft.** A slice of section 8.3's P2 that needs no people store: **a project and a workspace are made with their owner, and the owner of each is read from its record.** Nothing is switched on: the person of every request is still the fixed owner, so no file changes by a byte (the fixed owner is stored as nothing), and a file that names a second owner is **still refused at load** (`owners_not_supported`; the maintainer's D-item of P7 lifts that).

- **Projects.** `Registry.AddOwned(person, …)` makes a project for a person (`Add` is the fixed owner's); **until the loader accepts a second owner it refuses one (`owners_not_supported`) and writes nothing** (FIX-2620, R2620-A P2-1: an entry the loader would drop on the next start would free its name for somebody else; the overlay's workspace records already refuse a second owner at the write, and a test pins that nothing is written; the slice that lifts the load check lifts both); the person must be a plain word (`owner.ValidPerson`: 1 to 128 of letters, digits and `._:@+-`). `Registry.OwnerOf(name)` is the record's owner (and false for a name that is not held). Onboarding stamps the person of the request's context (`access.PersonFrom`), and the fixed owner when there is none.
- **Workspaces.** `workspace.Spec.Owner` and `workspace.Record.Owner` carry it; the Docker provider writes it on the record, and a second `Create` of the same workspace for **another person** is the `spec_conflict` refusal it already gives for another root. The overlay store writes it (and still refuses a second owner at write and at read) and answers `WorkspaceOwner(id)`. The ensurer makes the workspace of the first `create_session` for the person of the request.
- **The one lookup.** `mcp.OwnersWith(base, projects, workspaces)` adds both to the Bridge's `Owners`: a project answers with its record's owner, a workspace `project/name` with its project's, a workspace by ID with its own; what is not held, a root and every other kind fall to the resolver below. `cmd/cirak` wires it after the registries exist.
- **Single actions.** `ownedCall` already asks the owner of the thing a tool names; it now finds the project's real owner. **A project that does not exist yet may be onboarded by anybody (it becomes theirs); one that exists only by its owner**, and the refusal is the one of every other thing that is not theirs.
- **Not done here (DESIGN-QUESTIONs):** **DQ-P2-1** the owner of a **native session** (OpenCode, Claude Code) has no Bridge record; the recommendation is to derive it from the project or workspace the session lives in (a session in a root that nobody owns is the fixed owner's) and to write nothing. It needs the session's project at the lookup, which today only discovery knows. **DQ-P2-2** project names are global: a second person asking for the name of a project that is somebody else's is refused, which tells them the name is taken (a name per owner would need the registry keyed by owner and the clone root by owner, P4). **DQ-P2-3** the console's project routes (`/projects/{name}/…`) run behind the gate's proxy and the person does not cross it: they make and read the fixed owner's projects; a signed header from the gate is the way, and it is a slice of its own. **DQ-P2-4** the **manager's view** needs the directory (section 8.3's P0, `internal/directory`), which is not on `main`; until it is, nobody is anybody's manager and nothing of it is built here.
- **FIX-2620 (review #2622):** besides the write-what-you-can-read rule above: **the onboarding service refuses** a project that exists and is not the person's (`FORBIDDEN project_not_yours`), so `ownedCall` of the Chat tool is no longer the only guard (P3-2); a workspace store that cannot be read answers "nobody's" (`!`, which no person can be), never "not held" (P3-4). **Creation paths not covered, named (P3-1):** the console's project register (DQ-P2-3) and **the machine's `create` call** (`internal/machine/agent.go`, a `workspace.Spec` from a closed argument set with no owner: a workspace made on a machine is the fixed owner's whoever asked); the slice that places work (NODE-N3) carries the owner with it. **Left:** P3-3 is DQ-P2-2.

## 14. As built: SEVERAL-USERS-P2, part 2 (task #2634), sessions

**Status: built in its PR, draft, on top of part 1 (#2620).** The record's DQ-P2-1 recommendation, built and **off**: **a session is owned by the owner of the project it lives in; a session in no project (a root) is the fixed owner's; nothing is written** (a file would have to refuse every owner but the fixed one, section 13, so it could store nothing).
- `Server.DeriveSessionOwners` (false: no lookup, no change, and nothing sets it today). With it: a **list** reads the project's place off each view (`Session.Project`, which a Claude session of a project's workspace carries), so a list asks nothing more than before; a **by-id** call (`ownedCall`: get, history, send, resolve, archive, unarchive, close, delete, the confirm id) and **the console's by-id reads** (`dashSource.mine`) find the session's project through discovery and ask the project's owner. The one answer for both is `seesSessionID`; a session that discovery does not show, or that has no project place, is the fixed owner's, so a second person is refused it (as before).
- **Single actions on a project** (publish, merge, archive of a project's work) are checked against the project's owner by `ownedCall` since part 1; the console's `/projects/{name}/…` routes are DQ-P2-3 still.
- **Where a session lives has three answers, not two (R2638-D P2-1, FIX-2638).** The view names a project: the project's owner. The view says it is in no project (a listed session, in a discovery that was whole): the fixed owner's. **Not known** (the discovery failed, left a part out ("unavailable" or "partial"), passed the 1,000 bound, or did not list the session): **nobody's**, the fixed owner and the administrator too: the first version took "the lookup found nothing" for "in no project" and would have given a session of bob's project to `default` on the conversation and send rows. A session that has a recorded owner is that owner's whatever the lookup says. The confirm id of a call is asked the same way as the session id (pinned by a test that fails when it falls back to the old check).
- **Open, not built (named by R2638-D):** **P3-2** the by-id cost: one discovery per id (two with a confirm id), only with the switch on, not measured; a second person could make the Bridge run discoveries, so P4 may want a cache and a rate bound. **P3-3** an execution of a session of bob's project that `default` starts is `default`'s execution (the owner recorded is the person who started it), so bob cannot poll the run in his own project: closed, not open, so a function gap and not a security one; it is a question for the desk with part 3.
- **Not done here:** an OpenCode session carries no project place on its view today, so it is the fixed owner's until the view says (DQ-P2-5, for the desk: derive it from the directory below `projects.clone_root`, which needs the clone root in the server); the manager's view (DQ-P2-4); the console's `/projects/{name}/...` routes (DQ-P2-3).

## 15. As built: SEVERAL-USERS-P0b (task #2662), the directory with a fake

**Status: built in its PR, draft; nothing is switched on (no part of the Bridge builds a `Resolver`).** This is the directory of section 3 and section 8.3's first slice, the part that needs no provider: `internal/directory` holds **the interface** (`Person`, `Chain`, `Reports`, `Administrators`; `ErrUnavailable`, `ErrUnknown`; the provider's own `sub` everywhere), **a fake** (`Fake`: in memory, also what a configured static directory of DQ-SU-14 would be until an adapter exists), and **the core** (`Resolver`) that puts the rules of section 3.3 and section 4 on any adapter. **No Keycloak adapter yet** (its role question of section 3.2 is still UNVERIFIED).
- **Cache of at most 60 seconds, and no longer.** An answer is served while its age is **below** the setting; at 60 s it is read again. A setting above 60 s is refused (the minute is the only age accepted, review #2385 P3-2).
- **Fail closed.** An unreachable directory is `ErrUnavailable` and **nothing it said before is served again**: the whole cache is dropped at the first failure, so there is no "within the minute of a good answer" after one. `IsManagerOf` and `IsAdministrator` answer no; `Status().Reachable` is false (the notice "The directory cannot be reached; you see your own work." is the page's). Own work does not come from here.
- **The chain is cut at depth 8** (`MaxDepth`, the setting `directory.max_depth`; a manager nine levels above does not see) with a `chain_cut` warning for the People page. **A loop gives no one sight through it:** a chain that runs into the person's own place is a loop whole; one that runs into a repeated person keeps the managers **before** the loop and drops the loop's people and everything above them (`Managers.Loop` says who), with a `loop` warning. `Reports` keeps only the people whose own cut chain holds the manager, so a report nine levels down or below a loop is not one.
- **Never nobody.** The first read must name an administrator (`ErrNoAdministrator`, a closed reason) and be reachable; a later answer that names none **is not accepted**: the previous set stays, the warning `directory_named_no_administrator` stands and `Warn` is called (the audit line). After a failure the previous set is gone too, so an empty answer then is refused, not served.
- **A person who is gone** (`Active` false) stops being a manager or an administrator at the next read (within the minute), and has no reports.
- **No provider name outside an adapter**, by a test: the files of the package itself name none of a list of providers, and no file outside `internal/directory/` and `cmd/` imports a subdirectory of it.
- **Not done here:** an adapter (Keycloak, plain OIDC claims, the static file); **the map from a provider's `sub` to Cirak's person id** (the people store of ADR-031 A4: today the core works on subs, and the caller maps them); the `Manager` relation in `internal/access` asking the resolver (section 8.3 P3 below); the setting `directory.max_depth` in the configuration.
- **FIX-2670 (review R2670-D, D204).** Each answer carries the **generation** of the resolver at the moment its request began; a failure raises the generation, and an answer read before a failure is **not stored after it** (a person deactivated meanwhile cannot come back from the cache). The age of an entry counts from **before the request**, so a slow answer is not younger than it is. `Reports` is `ErrUnavailable` when the directory fails in the middle of its loop (no shorter list that looks whole). The previous administrators are kept for **one hour** (`KeepAdministrators`) from the last answer that named one, and no longer: after it nobody administers until a non-empty answer (DQ-2670-1, as D204 decided).

## 16. As built: SEVERAL-USERS-P3 (task #2662, part 2), the read-only views on the fake directory

**Status: built in its PR, draft, on top of section 15; nothing is switched on** (no part of the Bridge builds a `team.Service`, and the console has no page that calls it). `internal/team` is the three things of slice P3 as **data and rules**, tested against the fake directory:
- **Team** (a manager): the people below them (`Resolver.Reports`, so the cuts of section 15 apply) with their agents' **state and job title (at most 80 signs) only**: the cells of the table that say `yes` for a manager. The type has no field for a conversation or for changes. The manager's own work is always on the page; an unreachable directory shows the notice of section 3.3 and nothing of anybody else. Each member carries **the count of times somebody looked** at their work ("They see your name on this list too").
- **People** (the administrator): every person who has work, with their nearest manager, their whole chain, the words **"chain cut at 8 levels"** or **"loop between A and B"** (section 3.2), every agent's state and title, the count of openings, and the directory's warnings (a loop, a cut, an answer that named no administrator). **Not an administrator: it does not exist** (`ErrNotFound`, no 403). An unreachable directory: nobody can be confirmed an administrator, so each person is shown their own work and the notice; a page begun while the directory fails is emptied to the notice.
- **`logged`**: `OpenConversation` (a manager or the administrator reading a conversation) and `Stop` (the administrator stopping an agent; a manager never) **write the line first** in the owner's history (who, what, which agent, when) **and show or do the thing after it**; if the line cannot be written, nothing is shown or done (`ErrNotLogged`). The owner reads and stops their own work with no line. Anybody else is told it does not exist. `History` lists a person's own lines, newest first, **to that person only** (`access.Own`: no manager, no administrator).
- Every verdict is a cell of `access.Allow`; the views name no cell of their own (a test reads the cells they depend on).
- **FIX-2670 (R2671-D P3-1).** `Team` asks the directory's status again after the members are built, like `People`: a directory that fails while the page is built gives the notice and none of the others.
- **Not done here:** the console pages (Team, People, the line in the History page) and their rows in the route tables; the `Manager` relation inside `internal/access` (`Relations` has no context and is called from places that have none: the views ask the resolver themselves, so no existing call changes) and with it the `Logged` verdict that `Check` still refuses (R2509-A P2-1); the real `Work` (the Bridge's own sources of state, titles and conversations) and the real `Logbook` (the History of `internal/history`, with the person on it); the map from a provider's `sub` to Cirak's person id; the invitation and the share of the server on the People page (the administrator's other cells); `directory.max_depth` in the configuration. **DQ-P3-2:** whether `access.Relations` should take the resolver (a context-carrying variant through every caller) or the views stay the one place that asks it. Recommendation: **the views stay the one place** for the manager rows until a second consumer needs them, because `Check` would otherwise need a context everywhere and an unreachable directory would turn into an error in places that have none.

## 8.8 SEVERAL-USERS-P4a: the people store (task #2716) — built, draft

**Status: built in its PR, draft.** `internal/people`: one private file `<state_dir>/people.json` (0600, the directory and every ancestor of it not writable by group or other and not a link, by the repository's own `security.CheckPrivateChain`, flock, atomic replace, 1 MiB, strict decode), **absent = today's Cirak**: the owner of the Cirak is the first person (`owner.Fixed`) and exists without a file until something is written to it. A person has an id (`p_` and 26 base32 characters; the owner's is `default`), a name (valid text, 80 characters), a language choice (`en`, `tr`, or none: none keeps the browser's own order, as the cookie of D209 does) and at most 4 identities `(iss, sub, client_id)` compared as exact strings. **There is no email field**: an email is never a key and never links (ADR-031 A4 section 3). An identity belongs to one person; the last one of a person is never taken; a person is never made by a login that arrives first (`ByIdentity` answers `ErrUnknown`). **A second person is refused** (`owner.ErrNotSupported`) unless the store is opened with `Several(true)`, which nothing sets until P7's D-item; a file that holds one is refused by a Cirak that does not support it.

- **Not done here:** no configuration key, no sign-in that makes or finds a person, no page, `owner.OwnerOf` is unchanged (the store gives it `PersonOf(iss, sub)` for the next slice), the language list is the store's own (`people.Languages`) until `internal/i18n` is on `main` (#2696), the map from the directory's `sub` to a person (ADR-044 section 3.1) calls `ByIdentity`.
