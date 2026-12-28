# ADR-044: Several people: who sees what, managers, the administrator, a shared machine, the directory and the guest's token

Date: 2026-12-28. Status: **PROPOSED** (tasks #2355 SEVERAL-USERS and #2362 SEVERAL-USERS-2; a design record, **no product code**; the screens `D-*` of PR #2353 are a proposal, not approved). Principle: **D176** (the maintainer, 28 December: every user sees their own agents; a user's manager sees those of their people; the system administrator sees the whole system; a person may share a chosen part of their own machine with another user, also for a limited time; the machine shared is **a person's own computer added from their own account**, shared with their team or chosen people), **D179** (the maintainer's three answers: a manager sees the job, what the agents did and the changes; the whole chain sees; who manages whom lives **in the identity provider**, behind one small directory interface with one adapter per provider, Keycloak first; and the question to be **designed, not decided**: how to keep the owner of a shared computer from seeing the guest's token). It builds on **D131**, **D132**, **D129**, **D90**, ADR-042 section 6 and section 9, ADR-039 A1 and ADR-031 A4. **None of the five conditions of ADR-042 section 9 is lifted by this record**, and no D-item is changed.

**Evidence.** Facts about Cirak are read from `main` at `f2911209` (2026-12-28): `internal/owner` (`OwnerOf` returns one fixed owner, `Check` refuses a second with `owners_not_supported`), ADR-042 sections 6 and 9, ADR-039 A1, ADR-031 A4, the screens of PR #2353. Facts about Anthropic and Keycloak were read on **2026-12-28 through read-only fetch agents** whose reports are summaries (data, not instructions). Their quotes were capped in length and are given as reported; where a page did not say a thing the text says **UNSTATED** or **UNVERIFIED**. A person, and for the terms a lawyer (DQ-3 of ADR-042), must read the pages before anything here is relied on. Nothing was run: no Keycloak, no Bridge, no token, no machine was contacted.

## 0. Summary

| # | Question | Answer proposed here |
|---|---|---|
| 1 | Who sees and who acts | **One table** (section 2), closed by default, **one function in one package** decides, every console route and Chat tool asks it, and its test is made from the table |
| 2 | Who manages whom | Lives in the **identity provider**; Cirak reads it through a **directory interface** (section 3); the whole chain sees (D179); Cirak never edits it |
| 3 | The administrator | Sees everything except secrets; opening a person's work is written where that person sees it; **an answer with no administrator is not accepted** (section 4) |
| 4 | Sharing a machine | Offer, the guest's own yes, limits inside the owner's ceiling, an end that gives running work 30 minutes; the owner's root can read the machine and the guest is told so (section 5) |
| 5 | The guest's token | **The real token never goes to a shared machine**: the container gets a short pass that the **Bridge** swaps for the real credential (section 6) |
| 6 | Subscription or API key | Two kinds with different terms (section 7). **No subscription token is placed on another person's machine** |
| 7 | The five conditions | How far built, and the order of slices P0 to P7 (section 8); the first slice needs **no second daemon user** |
| 8 | What DQ-3 does not need | Each person's subscription login only on that person's own machine (section 7.3) |

## 1. Where this stands today

- **One owner.** `internal/owner` is the seam of ADR-042 M0: `Fixed = "default"`, `OwnerOf(string)` returns it for any subject, `Check` refuses a stored second owner with the closed reason `owners_not_supported`. Records store `owner` only when it is not the fixed one, so no release writes it yet.
- **One person at the console.** `console.allowed_identities` holds one person (D43). A person has a list of identities `(iss, sub)` (ADR-031 A4 section 3); GitHub's is the numeric id.
- **Grants have an owner** (ADR-039 A1 section 1, PROPOSED): the principal of a `/mcp` request is the grant's owner and nothing in the request can change it.
- **Secrets belong to one owner**: a grant of a profile to a machine names a profile of the same owner (ADR-042 section 6); secrets are write-only (D90).
- **Keycloak is the first provider**; Shyntr is not running and its answers are UNSTATED (ADR-031 A4 sections 5 and 8).

## 2. Who sees and who acts (task item 1)

Five relations to a thing, **decided per request** from the person's identity and the directory (section 3), never from anything the request says about itself:

- **its owner**: the person whose agent, job or machine it is;
- **their manager**: any person above the owner in the chain (D179 answer 2), at any level;
- **the administrator**;
- **owner of the machine**: the person whose computer an agent of somebody else runs on (a shared machine); on the server this column does not exist;
- **anyone else**.

Words in a cell: `yes` the person may; `logged` may, and **a line is written in the owner's history** ("Elif Demir looked at Hopper's steps, 28 Dec 14:03", shown in the History of the owner and counted on the Team page); `told` Cirak shows the person nothing, **but with root on that machine they can read it, and the guest is told that before saying yes** (section 5.4); `write` may set and replace, never read (D90); `no`.

<!-- who-table:begin -->
| row | its owner | their manager | the administrator | owner of the machine | anyone else |
|---|---|---|---|---|---|
| see: state | yes | yes | yes | yes | no |
| see: job | yes | yes | yes | yes | no |
| see: conversation | yes | logged | logged | told | no |
| see: changes | yes | logged | logged | told | no |
| see: results | yes | yes | yes | no | no |
| see: secrets | write | no | no | no | no |
| see: limits | yes | yes | yes | yes | no |
| see: machines | yes | no | yes | yes | no |
| act: stop an agent | yes | no | logged | no | no |
| act: send a message to an agent | yes | no | no | no | no |
| act: merge | yes | no | no | no | no |
| act: start an agent | yes | no | no | no | no |
| act: set a person's share of the server | no | no | yes | no | no |
| act: share one's own machine | yes | no | no | no | no |
| act: end a share | yes | no | no | no | no |
| act: change who manages whom | no | no | no | no | no |
<!-- who-table:end -->

How to read it:

- **state** is that an agent exists, its name, project, working or idle, its memory. **job** is the title and the task text. **conversation** is what the agent did (the steps of the transcript, ADR-041) and what the person typed. **changes** are the diff and the branch. **results** are the pull request and the final answer. For the **owner of the machine**, state and job are what the machine's page shows (the screen `D-Machines` says "can see what runs there"); conversation and changes are `told`, the results are `no`.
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
  Person(ctx, iss, sub)      -> Person{ID, Name, Active}          // who this login is; Active false = gone
  Chain(ctx, personID)       -> []personID                        // managers, nearest first, whole chain, loops cut
  Reports(ctx, personID)     -> []personID                        // everybody below, all levels
  Administrators(ctx)        -> []personID                        // never empty (section 4)
  Revision(ctx)              -> opaque string                     // changes when anything above changed
errors: ErrUnavailable (cannot be reached), ErrUnknown (no such person)
```

`personID` is **Cirak's own stable id** for the person (kept with the `(iss, sub)` list of ADR-031 A4), so a provider change keeps the person's agents. The adapter maps the provider's words to these five calls and **nothing else**; the rest of Cirak sees only `Person`.

### 3.2 Where the manager is kept

- **Whole chain, nearest first, no cycles.** The whole chain sees (D179 answer 2). The adapter returns the chain; the core **cuts it at a loop and at depth 8**. A loop (A manages B manages A) gives **no one** sight through the loop (fail closed) and the People page tells the administrator "loop between A and B". A person **without a manager** is seen by themselves and the administrator only.
- **In Keycloak (first adapter), proposed:** a user attribute `manager` holding the manager's `sub`, and a group `cirak-admin` for administrators. A group tree per team is the other way (DQ-SU-1). The adapter reads it through the **Admin REST API with a service account** that holds the realm-management roles to read users and groups only; the documentation says `view-users` lets "A realm administrator can view all users and groups in the realm." and `query-groups` "can see the Groups section in administration console and can search for groups in the realm." (Keycloak server administration guide, version 26.8.4, read 2026-12-28; the page shows no date). **UNVERIFIED:** that those roles alone are enough to read a user's custom attribute and a group's members (the endpoint paths `GET /admin/realms/{realm}/users/{id}/groups` and `.../groups/{id}/members` and the REST reference page were not retrieved: the reference returned 404 and the long page was truncated); that a service account can hold exactly those roles and no more (the page lists them as client roles of `realm-management`, and says "Having an admin role is not enough on its own to call the Admin REST API." and that the client needs the `kc-admin-api` client scope). **A worker with a Keycloak must check both before slice P0 is accepted** (L0 of ADR-031 A4 already runs a temporary official Keycloak in CI).
- **Claims versus the admin API.**

| | Claims in the token (`groups`, a `manager` mapper) | Admin REST API (service account) |
|---|---|---|
| Rights Cirak needs | none beyond the login | a service account with read roles; a secret to keep (write-only, D90) |
| How fast a change shows | **at the next token or sign-in**; a token already issued says what it said ("Outstanding tokens must expire naturally.", Keycloak guide) | at the next directory read (Cirak's cache, section 3.3) |
| A person who left | their token lives until it ends; their session ends only when the provider's session does | `Active=false` at the next read |
| Provider is down | Cirak has the claims of the signed-in session | `ErrUnavailable` |
| Fits a plain OIDC provider | **yes, the only way** | needs the provider's own API (the custom adapter) |

  **Rule: the token says who the person is (`iss`, `sub`) and nothing about rights.** Manager, chain and administrator come from the directory read, never from a claim of an old token. A **claims-only adapter** (a plain OIDC provider with no API) is allowed, and then its freshness is the age of the session: for it the sign-in is **re-asked every hour** (`max_age`), said on the People page. The Keycloak adapter uses the API.
- **Shyntr, plain OIDC and a custom HTTP provider fit the same five calls.** Shyntr: its `max_age`, `prompt=login`, `auth_time` and any admin API are UNSTATED (ADR-031 A4); until a real instance shows them it uses the claims-only adapter. Plain OIDC: the claims-only adapter. A custom provider: a small HTTP adapter against a documented JSON shape (`GET /people/{sub}`, `/people/{id}/chain`, `/people/{id}/reports`, `/administrators`); a company with its own staff directory writes that one adapter. **Changes happen only inside `internal/directory/<adapter>`.** A test makes the rule hold: no file outside an adapter's directory may import it or contain the provider's name (slice P0).

### 3.3 How fast a change takes effect, and when the provider is down

- The core **asks the directory for each request class and caches the answer for at most 60 seconds**, keyed by `Revision`. A person removed from the provider is `Active=false` for Cirak within about a minute, and **every view of their people and every grant of theirs stops** then (their running agents are stopped by the administrator or by a rule: DQ-SU-12). A manager who changes: the old manager loses sight within the same minute.
- **When the directory cannot be reached** (`ErrUnavailable`): **fail closed for others' work.** A manager sees only their own work, an administrator sees only their own and **sees the notice** "The directory cannot be reached; you see your own work." No view of another person's work is served from an old answer. **Own work continues:** agents run, the person sees and drives their own, because their own-ness comes from the signed-in identity and Cirak's own person record, not from a fresh read.
- The shell and the admin socket of the operator (ADR-020, ADR-031) are **not changed**: a person with the shell as the Bridge user keeps the break-glass of today (DQ-SU-12).

### 3.4 What the manager sees and how the person knows

A manager sees, for each person below, their state, job, results, and with a `logged` line the conversation and the changes (section 2). The Team page says, as the screen `D-Team` does, "They see your name on this list too", and each person's History lists **who looked at what and when**. A person is told **in the console** when their manager changes (a line), because the provider changed it, not Cirak.

## 4. The administrator (task item 3)

- Sees every agent, job, result and every number of the system, **no secret** (section 2). **Opening a person's work is written where that person sees it** (`logged`). The count of such openings is on the People page.
- **Administrators come from the directory** (`Administrators`), not from Cirak's own list. **The first administrator is the person that exists today** (owner `default`): when the first person signs in through the provider, the record of today is bound to their `(iss, sub)` by the guarded path of ADR-031 A4, and they are administrator **until the directory names others**.
- **Nobody can remove the last administrator.** Cirak cannot remove anyone (the provider does); so the rule is: **an answer of the directory that names no administrator is not accepted.** Cirak keeps the previous set (the last administrator stays), **writes a warning** on the People page and an audit line, and refuses to leave several-user mode with nobody who can administer. A start with no administrator in the first read is refused with a closed reason.
- The administrator **sets the share of the server per person** (D129, D131; screen `D-People`), invites and removes people **through the provider** (a link), and sees whether a person has a machine.

## 5. Sharing a machine (task item 4)

### 5.1 Whose machine, and with whom

The machine is **a person's own computer added from their own account** (ADR-042 pairing, M1.2), never the server (D176, second statement). The **owner of the machine** offers a part of it to **chosen people or to their team**. The server's share per person stays the administrator's (D129).

### 5.2 The steps

1. **Offer** (screen `D-Share`): who, **how much memory and how many CPUs the owner keeps** ("You keep 24 GB", "You keep 6"), **until when** (today, a date, "no end"). Written as a record owned by the machine's owner, `state=offered`.
2. **The guest's yes.** A guest sees: whose computer, how much, until when, and the plain sentence (section 5.4). **Nothing starts before their yes** (`D-Share`: "Her agents and their logins run on your computer. She is told so, and nothing starts before her yes."). They may refuse, and they may **leave at any time** (a share ends the moment they say so).
3. **Active.** The machine is a place of the guest's workspaces inside the limits of the share; the scheduler's rule of ADR-042 section 8 is the same everywhere: **a start over the share is refused with the numbers**. The owner's own use is **not preempted**: the owner keeps what they said they keep.
4. **The end** (by the time, by the owner pressing "End now", by the guest leaving, or by a person leaving the provider): **no new work starts; running work gets 30 minutes, then stops; the workspace's files go back to the guest** (`D-Share`). How the files go back is open (DQ-SU-11): the machine's link can carry the guest's workspace out as a bundle to the server's store before the machine drops it; **UNVERIFIED**, nothing of it is built.

### 5.3 Team, late joiners, the owner's ceiling

- **Team** is read from the directory (section 3). **Recommendation (DQ-SU-6):** the people who report to the same manager as the owner and the owner's own reports, **at the time of the offer**; a person who joins the team **later is offered**, never added silently, and says their own yes; a person who leaves the team (or the provider) loses the share **at the next directory read** (within the minute of section 3.3).
- **Limits per guest** are the owner's: a guest's share is never above what the owner offered; the sum of guests is never above what is offered. The server cannot raise it. The **owner's ceiling** (what they keep) is a hard bound for the scheduler, in the machine's own accounting (ADR-042 section 8), **and the machine agent enforces it with the container's memory and CPU limit** (D129), not only the scheduler.
- **Share records have an owner and an audit line** (`owner=`, ADR-042 section 9): who offered, who said yes, when it ended and why.

### 5.4 What the owner of the machine can see, said plainly

Cirak shows the owner of a machine the **state and job** of agents that run there and **nothing else** (section 2). **But the owner is the administrator of that computer**: with root they can read the guest's code, the workspace's files, the conversation (the transcript the agent wrote there), a process's memory and **the pass of section 6 while it lives**. Cirak **cannot prevent this**; it can only **say it**. The guest's yes screen says it in these words, with no softening: "This is somebody else's computer. The owner can read your code and what your agent says while it runs here." A guest who does not want that **says no**, and an agent of theirs runs only on the server share or on their own computers.

## 6. The guest's token on a shared machine (#2362 item 2; D179 question)

**The question:** how to keep the owner of a shared computer from seeing the guest's token. **Answer proposed: the machine never has the real token.**

### 6.1 The design: a pass through the Bridge

- The container's environment is the gateway method of the documentation: `ANTHROPIC_BASE_URL` points at **the Bridge** and `ANTHROPIC_AUTH_TOKEN` holds a **pass**. The documentation says of `ANTHROPIC_AUTH_TOKEN`: "Use this when routing through an LLM gateway or proxy that authenticates with bearer tokens", sent "as the Authorization: Bearer header", and of `ANTHROPIC_BASE_URL`: "To route requests through a custom API endpoint, set the ANTHROPIC_BASE_URL environment variable instead." (Claude Code `authentication`, read 2026-12-28, no date on the page). `llm-gateway` adds: "Anthropic doesn't endorse, maintain, or audit third-party gateway products".
- **The pass is for one run, one agent and a short time.** It is a random value of 256 bits, **bound to** (run id, agent, guest, machine), valid until the run ends or for **60 minutes at most**, whichever is first (a longer run asks the Bridge for a new pass through the run's own link); **revoked at once** when the run ends, the share ends, the guest leaves or the machine is revoked.
- **The Bridge puts the real credential on the request.** The Bridge, which is the main server and **already publishes from the main server**, receives the call, checks the pass (live, bound, not over budget), **removes the pass, adds the real credential** of the guest, and forwards to the model's address. The real credential is **read from the Bridge's own store** (the profile of the guest, D90) and **never leaves the Bridge host**; it is not in a frame to the machine, not in the machine's memory, not in a file. This is stronger than ADR-038 A9's "token by frame" for the same reason: with the frame the machine's process has the value in memory, with the pass it does not.
- **The machine can reach the Bridge's gateway and the hosts the template allows; nothing else** (the egress proxy of ADR-038).
- **Per-pass limits** at the Bridge: a request-rate and a token budget per pass and a model allowlist, so a pass misused by the machine's owner is **bounded to one run's budget** (DQ-SU-8).

### 6.2 What is left, said plainly

1. **The owner of the machine sees the code and the conversation** (section 5.4) and **can use the pass while it lives**, against the Bridge's gateway, within the pass's budget. They cannot use it after it dies and cannot read the real credential.
2. **The administrator of the main server can reach the real token**: the Bridge's user and root on the Bridge's host hold it. This is the same trust as today (one server whose administrator is trusted with every secret, D90), and said here so nobody thinks otherwise.
3. **The Bridge sees every request** of the guest's run (it must, to swap the credential). It writes no body; it counts.
4. That `api.anthropic.com` accepts a bearer **added by a gateway** for a subscription token is **UNVERIFIED** (F5 of ADR-038 A9); for an **API key** it is the documented method, so section 6 is proposed **for API keys only** (section 7).

### 6.3 The alternatives

- **Confidential computing with attestation** (a machine that proves its memory is closed to its owner, and releases the real token only to a proven machine): the only way to give the real token to a machine whose owner is not trusted. **Not for the first machines**: a Mac and a Windows PC (D131) offer no such mode to a user, a server with it is a different kind of host, and the proof's own chain is UNVERIFIED here. Written down so it is not forgotten.
- **The guest's own computer as the token holder**: the guest's subscription token lives only on a machine of the guest's. **This is the safe way for subscriptions** and is the default of section 7.
- **The machine owner's own account**: the owner's credential pays for the guest's work. For an API key this is an arrangement between two persons; for a subscription it means "make your Account available to anyone else" (section 7). **Not recommended.**

## 7. Two kinds of credential and what the terms say (#2362 item 3)

Both the gateway design and the subscription depend on words by Anthropic. **I quote what the fetch agent reported on 2026-12-28; I did not read the pages myself and the help-centre article was not fetched. This is not a legal reading** (DQ-3 of ADR-042 stays the maintainer's).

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

**Claude Code authentication and gateway pages** (no dates): the gateway method above; "For CI pipelines, scripts, or other environments where interactive browser login isn't available," then "generate a one-year OAuth token with claude setup-token"; "This token authenticates with your Claude subscription"; the page `llm-gateway-connect` says "Don't put the credential in a project's .claude/settings.json." Other people's machines or a shared machine: **NOT FOUND** on any page.

### 7.2 The two kinds, answered

| | API key behind the gateway (`ANTHROPIC_BASE_URL` + `ANTHROPIC_AUTH_TOKEN`) | claude.ai subscription (OAuth, `setup-token`) |
|---|---|---|
| **A person's own** credential used by Cirak for **that person's** runs, on a machine of theirs | **Allowed** by the pages read: the key is the documented developer method and a "secrets manager" is a named place | **Allowed** for the person with the unmodified binary, "their own Claude subscription"; the token stays on their own machine |
| Credential on a **shared machine of another person** | The design of section 6 keeps the key at the Bridge. **Unanswered** by the pages: nothing says whether a machine's owner using a pass is "intermediating" | **Not allowed**: "make your Account available to anyone else", and a gateway that routes through consumer subscriptions is named in the AUP |
| **One operator's** credential used by **many persons** | **Unanswered**, and the sentence "Customers may not pay for, resell, or intermediate Claude usage on their end users' behalf" speaks to it; "the customer's own authorized users" may be allowed. **Reading by a lawyer** | **Not allowed** ("share", "on behalf of their users") |
| Cirak **stores** several persons' credentials on one server | A key per person in the Bridge's store is a secret in a "secrets manager" (**allowed** by the pages read; unanswered for others' keys) | "collect, store, or intermediate Claude.ai credentials or session tokens" is **named**; whether it reaches a self-hosted tool of a company is **unanswered**. **DQ-3 stays** |

**Safe default, stated as a rule: No subscription token is placed on another person's machine.** Nor is one stored by the Bridge for a person who is not the operator, until DQ-3 is answered. For the server's share and for shared machines the credential is an **API key of the person who runs the work** (their own, DQ-SU-9), behind the pass of section 6.

### 7.3 A design that does not need DQ-3

DQ-3 (ADR-042) is a lawyer's reading before a second person's token is stored. This design can go **without it**: **each person's subscription login lives only on that person's own machine** (the owner of the token is the owner of the machine, the machine is the person's, the binary is Anthropic's and unmodified). The server holds **no subscription token of a second person**; the Bridge holds only **API keys** (a person's own, from their own Console account). A person without an API key works only on their own machines. So the maintainer can answer DQ-3 later and the several-people slices P0 to P6 still work.

## 8. The five conditions, the order of slices, and isolation (task item 5)

### 8.1 How far each is built, on `main` at `f2911209`

| # | Condition (ADR-042 section 9) | State today | Needs |
|---|---|---|---|
| 1 | Isolation: one daemon user (or VM) per owner | **Not built.** One rootless daemon user (`cirak-ws`) holds every workspace | Slice P4 |
| 2 | Quota per owner (compute, disk, number, watermark) | **Not built** for owners; limits are per workspace and per project (D129) | Slice P4 |
| 3 | Identity: every request carries the person | **Partly:** the provider login exists (ADR-031 A4, `(iss, sub)`); grants have an owner (ADR-039 A1, **proposed**). `OwnerOf` is a **constant** | Slice P2 |
| 4 | Audit: `owner=` on every line, no cross-owner read | **Partly:** `owner=` is on lines (M0); no cross-owner filter exists because there is one owner | Slices P1, P3 |
| 5 | Secrets: a profile has one owner; a grant names a profile of the same owner | **Designed** (ADR-042 section 6), built for one owner | Slices P2, P6 |

### 8.2 Isolation between owners, and the memory of a second daemon

A second owner who works **on the server** needs their own rootless daemon user (or VM) with its own state directory, socket and egress network. **The memory cost per extra daemon is UNMEASURED** (daemon, container runtime, rootless helper and the egress proxy each hold memory; the server has 8 GB); this record **does not guess a number**. A measuring task must report the resident memory of one idle owner on this server before P4 starts, and P4's quota rule must count it as the **fixed cost of an owner**. The screen `D-People` already shows "the server has 1.2 GB of memory left".

**Recommendation (DQ-SU-7): do the first several-people release on the machines of the people**, not on a second daemon of the server: a person's own computer is **its own isolation** (their machine, their docker, ADR-042), so condition 1 holds by construction for work that runs there, and the server needs **no second daemon user** for it. A **server share for a second person** waits for P4.

### 8.3 Slices, smallest first (each: RED first, mutants named, two independent security reviews as D144; none before ADR-042 M1 is live)

| Slice | What | Lifts nothing yet |
|---|---|---|
| **P0** | `internal/directory`: the interface, a fake, the Keycloak adapter against the temporary Keycloak of L0, the "no provider name outside an adapter" test | no user-visible change |
| **P1** | `internal/access`: `Allow` and its table-driven test from section 2; every console route and Chat tool asks it; lists filtered, ids hidden | closed by default; one person only |
| **P2** | People store: a person record per `(iss, sub)`, `OwnerOf` takes the person, a session carries the person, grants take the person as owner (ADR-039 A1). **Still refuses a second owner** | |
| **P3** | Read-only views: Team (manager), People (administrator), `logged` lines in the History of the person | needs P0 to P2; a second person may exist **on their own machine only** |
| **P4** | Isolation and quota: one daemon user per owner on the server, the share per person, the watermark; the measured memory | condition 1 and 2 |
| **P5** | Sharing a machine: offer, yes, limits, end (section 5) | |
| **P6** | The pass and the gateway for API keys (section 6); the per-pass budget | condition 5 for shared machines |
| **P7** | **The maintainer's D-item** removes `owners_not_supported`, after a test shows each of the five | |

`cirak config check` refuses several people until P7 (as ADR-042 section 9 says), **so P0 to P6 can be built and tested behind the refusal**.

## 9. DESIGN-QUESTIONs, in plain words

### DQ-SU-1: where the manager is kept in Keycloak
A user attribute `manager` holding the manager's `sub`, or one group per team. Recommendation: **the attribute**; a chain is then one read per level, a person has exactly one manager, and a group tree makes "the manager of the team" ambiguous when a team has two leads. The adapter hides it: a company with groups writes its own mapping.

### DQ-SU-2: how fast a change must reach Cirak
Recommendation: **at most 60 seconds**, by a cache keyed by the directory's revision; a claims-only provider (no API) has its sign-in re-asked **every hour**. A shorter time costs the provider more requests; a longer one lets a departed person's manager keep sight.

### DQ-SU-3: does a manager's opening a person's steps and changes get written to that person?
Recommendation: **yes**, a line in the person's History for the **conversation and the changes**; the list of agents, state, job and results are not logged. It is how the person can trust that being looked at has a trace (screens `D-Team`, `D-People`).

### DQ-SU-4: may a manager stop an agent of their people?
Recommendation: **no.** "You are looking. Ayşe decides." The administrator may stop (logged), and the manager can ask the person or the administrator. A manager who may stop can also be wrong at the wrong moment.

### DQ-SU-5: is an administrator's opening of anyone's steps written to that person?
Recommendation: **yes**, as the screen `D-People` already says; the same word `logged`.

### DQ-SU-6: what "team" means for a share
Recommendation: the people with the **same manager as the owner, and the owner's own reports**, **at the time of the offer**; **later joiners are offered, not added**, and a leaver loses the share within the minute of the next read. The other choices (the whole chain below the owner; a named list only) are one setting each.

### DQ-SU-7: the order, server share or own machines first
Recommendation: **own machines first** (P0 to P3, P5, P6), the **server share for a second person later** (P4), because a person's own computer is its own isolation and the cost of a second daemon is unmeasured.

### DQ-SU-8: the pass of the gateway: how long, how big
Recommendation: **one run, 60 minutes at most, renewable by the run's own link**, with a **per-pass token budget** that the guest sets (default: what one run needs) so that a pass used by the owner of the machine is worth one run, not an account. Longer or unbounded passes make the leftover of section 6.2 larger.

### DQ-SU-9: whose API key pays on a shared machine or on the server's share
Recommendation: **the key of the person who runs the work**, from their own Console account (write-only in the console, D90); the owner of the machine and the operator do not pay for another person's runs. The case "one operator's key for many persons" is **unanswered by the pages** and goes to the lawyer with DQ-3.

### DQ-SU-10: the subscription for several people
Recommendation: **keep DQ-3 with the maintainer** and **go without it** (section 7.3): a subscription token stays on its owner's own machine, never on another person's, never stored by the Bridge for someone else. The sentence "Customers may not pay for, resell, or intermediate Claude usage on their end users' behalf" and the AUP's "route requests through consumer subscriptions" are what the lawyer reads first. **I did not fetch the help-centre article on Claude Code with a Pro or Max plan**; a person should.

### DQ-SU-11: how the guest's files go back when a share ends
Recommendation: **carry the workspace out as a bundle through the machine's link into the server's store before the machine drops it**, and show the guest where it is; if the machine cannot be reached, the files stay on it and the guest is told so (the owner can delete them, ADR-042 section 6). **UNVERIFIED**: needs a slice of its own.

### DQ-SU-12: the administrator when the directory is down, and a person who left with agents running
Recommendation: **the operator's shell and admin socket stay as they are** (no new break-glass in the console), the directory's `ErrUnavailable` shows administrators only their own work (fail closed), and an agent of a person who is `Active=false` is **stopped by Cirak after its running turn**, not killed, with a line the administrator sees. A person who left keeps their files for the period the administrator sets.

## 10. What this record did not do

- It wrote **no code**: only a test of the document (`internal/releasecheck/adr044_several_users_test.go`) that parses the table of section 2 and holds its rules.
- It **ran nothing**: no Keycloak, no gateway, no Bridge, no real token. The Keycloak facts and the terms are from fetch-agent summaries of 2026-12-28; the REST reference of Keycloak was a 404, the long administration guide was truncated before the chapters on protocol mappers and events, and the Claude help-centre article was not fetched.
- It **decided no D-item** and lifted **none** of the five conditions. The screens `D-*` are not approved; if they change, section 2's wording (not its rules) changes.
- It **measured no memory** (section 8.2).
