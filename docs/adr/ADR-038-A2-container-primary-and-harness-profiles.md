# ADR-038 Amendment A2: container mode as the primary target, harness profiles, terminal-free operation (D89, D90)

Date: 2026-12-20; accepted 2026-12-21 (D92). Status: **ACCEPTED**. The first two decisions are **the maintainer's** (**D89**, container mode becomes the primary deployment target and Coder is not used; **D90**, harness profiles are configured once in the console
and applied to every new workspace; both recorded on issue #117, 2026-12-20; **D91**, the console "Add worker" is a real write action, is recorded in section 3). **D92** (2026-12-21) answers the six DESIGN-QUESTIONs of the first draft, all as recommended: **this record is **ACCEPTED**, and section 7 quotes the six decisions. This amendment amends ADR-038 A1
sections 1.1, 1.2 and 7 (the order in which the deployments are built and which is the target) and ADR-038 sections 7.3 and 14 (what is mounted into a workspace). It writes no code, changes no default, and changes no D-item. Task #1450.

**Evidence base.** Facts about Cirak cite `main` `0bb2449` (2026-12-20). The facts about Claude Code authentication are from one read-only fetch of the official page
(https://code.claude.com/docs/en/authentication, 2026-12-20; a subagent whose output was treated as data); nothing was run against a daemon, a container, a live Bridge, Claude Code or OpenCode. The reasons for
D89 about Coder are the maintainer's, recorded here as given and not re-checked. A fact that no source settles is marked **UNVERIFIED**, and every UNVERIFIED item that a slice depends on has a "does not ship" outcome in section 5.

## 0. Summary

| # | Topic | Decision or design |
|---|---|---|
| 1 | Primary target | **Container mode** (Cirak as a container, workspaces as containers on the rootless `cirak-ws` daemon) is the primary deployment target (D89); the A1 1.2 preconditions stay the gate; Kubernetes follows after Docker is proven live. |
| 2 | Coder | Neither used nor forked (D89). A lean container approach on ADR-038 and A1. |
| 3 | Harness profiles | A **named profile** (`default` and others), stored in the Bridge's state, named by a template's `profile` field, holds the Claude Code, OpenCode, GitHub and git settings once; every new workspace gets it (D90; section 2). |
| 4 | Secrets | **Write-only** in the console, never displayed back, never accepted from Chat or MCP, delivered as read-only files under `/run/secrets` (2.2). |
| 5 | Claude authentication | The documented one-year `claude setup-token` token as the default **candidate** (it ships as the default only after `apiKeySource` and a completed worker-profile run are shown live), or the existing per-worker login (selectable, and the answer when account plugins or connectors are needed); what is VERIFIED and what is not is in 2.3; the choice is D92 item 1. |
| 6 | Terminal-free | Every routine operation has a console path; the terminal is break-glass (section 3, with the gaps and the slices that close them, and D91's console "Add worker" as **console via D91**). |
| 7 | Resources | Targets to be measured in the W7 and CC1 evidence (section 4). |
| 8 | Slices | HP1 profile store and console forms, HP2 render and mount, HP3 Claude auth, HP4 OpenCode render, behind the W7 and CC1 live checks (section 5). |
| 9 | Decided (D92) | The six DESIGN-QUESTIONs are answered, all as recommended (section 7); nothing in this record waits for a maintainer answer. HP1's own two open questions are in section 10. |

This amendment writes no code and changes no D-item; it changes no default.

## 1. Container mode is the primary target (D89)

**Decision (D89, maintainer, 2026-12-20).** Coder is neither used nor forked: its resource cost is too high for the purpose, its Tasks API was removed (the agent loop moved to Coder Agents with provider API keys) and `coder/agentapi` is archived
(the maintainer's reasons, as given). A lean container approach on this repository's own ADR-038 and A1 code is the way. **Container mode becomes the primary deployment target**: Cirak as a container and the workspaces as containers on the rootless
`cirak-ws` daemon.

**What it supersedes.** D89 words it as superseding "host binary stays default" of D84 / A1 row 2; in A1 that sentence is 1.1's "the host binary is the default" (and the first row of the summary table, D83 item 1), and
the Docker row says "a second option after the migration". So: A1 1.1's sentence "the host binary is the default" and the ordering of A1's summary table, where Docker is "a second option after the migration" and the host binary is the recommended path. After this amendment the
**designs and slices are built toward container mode**; the host binary remains the way Cirak runs **until the gate below is met**. "Primary target" says where the work goes and what the documentation will recommend once the gate is met; it does not move the
shipped default today.

**macOS and Windows.** A1's first row keeps the host binary as the default "on a single machine, on macOS and on Windows" (D83 item 1). Container mode needs the rootless `cirak-ws` daemon, which this design builds for Linux only. This record reads D89 as **not** changing macOS and Windows (they stay host-only); D89's wording does not say, and D92 item 6 confirms it: macOS and Windows stay host-binary only, container mode is Linux-only, and the documentation says so once the gate is met.

**What it does not change (the gate).** The A1 1.2 preconditions are the gate, unchanged and all required:
1. slices **W0 to W7** of ADR-038 are merged and green, **H1** is in place, the **workspace agent** exists (AG1), and **no write-capable host-mode harness is left** (A1 1.2 item 1);
2. the transcript source works without a host path (A1 section 5);
3. state is on volumes or bind mounts the operator owns (A1 1.2 item 3);
4. **the rootless-socket-only mount** of CC1 (`deploy/cirak-container/`, experimental, not supported, not shipped) **is shown live**: a container user that can use the rootless daemon's socket and no other daemon access (A1 1.2 item 4). If it cannot be shown, the Cirak container does not ship.
The live checks are the runbook `docs/runbooks/ADR-038-A1-docker-live-check.md` (W7 and the A1 slices). Until the gate is met, `workspace.provider` stays `host`, `README.md` and `docs/QUICKSTART.md` keep describing the host install, and no release asset, workflow or channel changes
(the same words as the CC1 files: experimental, not supported, not shipped).

**Kubernetes.** D89 sets the order: after Docker is proven live. KS0 and KS1 stay **not scheduled**; whether ADR-038 9.2's threshold is then met is a separate decision of the maintainer, not made here.

## 2. Harness profiles (D90)

**Decision (D90, maintainer, 2026-12-20).** Harness profiles are configured once in the console and applied to every new workspace. The maintainer never defines `opencode.json`, Claude Code settings, tokens or a `gh` login per container.

### 2.1 The profile

- **Storage.** The Bridge's state, owned by the Bridge user: a strict file `profiles.json` (mode 0600, in a 0700 directory, the same strict-file rules as the templates file: bounded size, no unknown or duplicate key) for everything that is **not** a secret, and one file per secret
  under a 0700 `secrets/` directory next to it (0600, created `O_EXCL|O_NOFOLLOW`, never read back through any route). A profile has a name (`[a-z0-9-]`, 1 to 32 characters), a description, an integer `version` and the sections below.
- **The template field.** A template (format 2, ADR-038 A1 section 2) may carry `profile`: the name of a profile. **A format-2 template without the field uses `default`.** The profile `default` always exists; **empty** it changes nothing (nothing is rendered or mounted),
  so every existing template and workspace keeps today's behaviour. A template that names a profile that does not exist is refused when a workspace is created from it (reason `profile_missing`) and listed by `cirak config check`.
- **Contents.**
  - **(a) Claude Code.** An authentication reference (2.3); the **user-layer settings**; a default model; the **approved extension set** of D81 (plugin and MCP **names only**, never contents; the Cirak connector stays denied whatever the set says), so that a new workspace starts with the names the maintainer
    approved once in the console (D85 item 4) and not with trust on first use per worker. The user-layer settings are **merged under** the Cirak-pinned `settings.json`: the pinned document **stays authoritative**, its read-only mount (ADR-038 7.3) is unchanged, and the
    profile can only **add** keys from a **closed list of keys** that cannot widen anything. The list starts with the default model alone; every other key (`permissions`, `sandbox`, `hooks`, `env`, MCP servers, `additionalDirectories`, an API-key helper, anything not on the list) is **refused** at the console and again at render.
    The reason is the ADR-035 3.4 finding: arrays **merge** across settings scopes (E28), so a free user layer could widen the pinned document and the inline document cannot remove entries. A key from the profile is **never merged as an array**: the render writes the profile's scalar keys into the one pinned file
    at the workspace's create (in the pinned file's own layer; where the pinned file already sets a key, the pinned value wins).
  - **(b) OpenCode.** An `opencode.json` body: providers, models, agents and a default model, with **provider keys only as secret references** (a reference is the name of a secret of this profile, never a value). The Bridge **renders** it per workspace into one file that is itself in the secret class (mode 0600, mounted read-only, never
    displayed or returned) with the referenced keys inlined, so that nothing depends on OpenCode's own variable substitution (whether the pinned OpenCode reads `{file:...}` is **UNVERIFIED** and is not relied on). The body is validated against a closed schema; an agent entry may not carry permission or tool settings that widen the workspace's pinned posture (ADR-038 7.3).
  - **(c) GitHub.** The gh login: one fine-grained token as a secret (D79: one token per worker and repository, the least privilege; a profile holds the default), delivered as the `gh` host file the CLI reads. It generalises what #1448 does per worker (`cirak worker add --gh-from <worker>` copies a login after an exit-code-only check): the console action sets the profile's login once instead of copying between workers.
    Whether `gh` works with a read-only configuration directory is **UNVERIFIED** (HP2); the fallback is a writable tmpfs copy made by the workspace agent at start.
  - **(d) git identity.** `user.name` and `user.email` (D79: `Cirak Worker` and `<owner>@users.noreply.github.com` by default), rendered into a read-only gitconfig; an identity equal to the operator's own global identity is refused, as `cirak worker add` refuses it.

### 2.2 Secrets

- **Write-only in the console.** A secret is set, replaced or deleted; it is **never displayed back**. The console shows only a **fingerprint** (a salted hash prefix, the salt being per Bridge and kept in state, so a low-entropy secret cannot be guessed from it), the **set-at** time and the **expiry** when
  the operator entered one (or, for the one-year token of 2.3, set-at plus one year, marked as an assumption).
- **A secret is never accepted from Chat or MCP.** No MCP tool takes a secret: not for prompt-injection reasons (a model that can set a credential can be talked into setting an attacker's) and not for transcript reasons (a value typed into a Chat session lives in that session's history). A secret enters only through the console form.
- **A secret is never in templates, labels, args or the env of the Bridge.** A template names a profile, never a value; no container label, command argument or exec argument carries one; **the Bridge's own environment never carries one** (so `/proc/<pid>/environ` of the Bridge, a core dump or a service manager's listing shows none).
- **The write route.** The console is read-only except for the dedicated sockets of ADR-031's amendments (the projects socket of ADR-033 S5, the extensions socket `console.extensions_socket` of D85 item 4, and D91's `console.workers_socket` for adding a worker, PR #1466, open). HP1 adds a fourth, **`console.profiles_socket`** (a socket of its own, D92 item 5; the Bridge's dedicated 0700 directory, 0600 socket, off unless set in both the gate and the Bridge; the same-user rule of D85 item 4 applies wherever a harness still runs as the Bridge's own user (host mode), where the form is refused because that harness could read the secret files), with a bounded body, an ADR-040 3.3 style write route and an **ADR-031 amendment** reviewed on its own. The value is **never echoed**: not in the response, the error text, the journal or the **AUDIT-01** line (`profile`, secret name, action
  `set`, `replace` or `delete`, fingerprint, and never a value). The proxy in front of the gate terminates TLS and therefore sees the request body: it must not log bodies (a prepared change in `docs/deploy/CONSOLE.md`, with the other proxy rules).
- **Delivery to the workspace.** Each secret reaches the container as a **read-only file** under `/run/secrets/<name>` (ADR-038 7.3's shape: a bind of a 0600 file the Bridge owns, `readonly`), never as an argument, a label or an exec `Env` entry: **never in the exec's `Env`**, because the Engine exec body is a request the Bridge sends and a value placed in it is a value the Bridge's process, its
  client library and a daemon log can hold.
- **The environment-variable exception.** `CLAUDE_CODE_OAUTH_TOKEN` must be an environment variable of the `claude` process (2.3). It is set **inside the workspace**: the wrapper `cirak-ws-run` (from the read-only volume of A1 section 4), which already starts `claude`, reads `/run/secrets/claude_oauth_token` and puts the value in the child's environment only. It is never set by the Bridge's own
  environment, never in an exec body, and never printed. **Limit:** the environment of a process is readable by **same-uid** processes in the workspace (the boundary AG1 states for the agent's own answer); the worker profile's sandbox is what keeps the model's tools from reading it, and that is **UNVERIFIED** for the environment (HP3).
- **The bind source is a path of the daemon's host.** A bind mount names a path on the machine of the rootless daemon. When Cirak itself is a container (section 1), the Bridge writes the secret files **inside its own filesystem** while the daemon resolves the bind source on the **host**: the directory the Bridge writes must be a host directory mounted into the Cirak container at the **same absolute path**.
  Whether CC1's mount shape allows that without widening the socket access is **UNVERIFIED**; HP2 does not ship without an answer (a profile with no secret is unaffected).
- **Whether the container can read the file is UNVERIFIED too.** The file is the Bridge's (`cirak`, 0600) while the container's user is a sub-uid of `cirak-ws`, in none of the host groups (Docker's rootless uid mapping; not shown on this host). ADR-038 7.3 makes `settings.json` 0640 in the group `cirak-wsx` and the OpenCode password 0600; neither shape is shown readable by the container user. HP2 and HP3 do not ship a secret-bearing profile without a shape that works (section 5, with the steps to try).
- **Delete and replace.** A deleted secret's file is removed with the profile's render directories at workspace delete (ADR-038 W6 rules); a replaced secret takes effect for new workspaces and on a workspace's restart (2.4). A workspace's rendered copies are 0700 directories of the Bridge and are never listed by any route.

### 2.3 Claude authentication

Two ways are documented or in use. The page read on 2026-12-20 (section 8) states the first; the second is how rc.13 and rc.14 workers log in today.

**Option A: the one-year token.** **VERIFIED** (the page): `claude setup-token` generates "a one-year OAuth token", "the token prints to the terminal after you approve access in the browser" and it **does not save it anywhere**, and the token is set as `CLAUDE_CODE_OAUTH_TOKEN`, meant for "CI pipelines and scripts where browser login isn't available"; it needs a Pro, Max, Ultra, Team or Enterprise plan; in the documented precedence it ranks fifth (after cloud-provider credentials, `ANTHROPIC_AUTH_TOKEN`, `ANTHROPIC_API_KEY` and an `apiKeyHelper`);
it **can't establish Remote Control sessions** and **can't fetch claude.ai connectors**; locally configured MCP servers still work. The issue that asked for this record quotes the team page as "scoped to inference only"; the authentication page read here does not use those words, so this record relies only on the two limits above.
**UNVERIFIED**: (1) whether **account plugin** sync (D81, D88: `design`, `engineering` loaded from the claude.ai account) works with this token (the page does not state it, and connectors do not); (2) whether `claude` reports `apiKeySource` as `none` under this token: **the Bridge's init verification refuses a run whose `apiKeySource` is not `none`**
(`i.APIKeySource != "none"` is the `api_key_source` check in `internal/adapters/claudecode/state.go`, a row 0 refusal that keeps the guard), so if the token reports another source **every run would be refused**; (3) whether a worker-profile run completes under the token; (4) the expiry of the **token**: the page says one year and gives no field to read it from, so the expiry is operator-entered or set-at plus 365 days.

**Option B: the per-worker login (`claude_config_dir`).** The page says `claude auth status --text` (Claude Code v2.1.318 or later) shows when a **stored login** ends, on a line that starts with `Sign-in` (`Sign-in ends: between ... and ...`, absent for other credentials or when no date is known), so this option's expiry can be read from the CLI, unlike the token's. In use (ADR-035 Q7 (a); the D81 and D88 probes of rc.13 and rc.14 ran on it): `claude auth login` once per configuration directory, the credentials kept by Claude Code in that directory (on Linux `.credentials.json`, mode 0600, per the page). In a workspace the directory is the writable `claude` bind of ADR-038 7.3,
so the profile would **seed** each workspace's directory at create. **UNVERIFIED**: how the CLI refreshes the login and whether copies of one login in many workspaces coexist (a refresh that rotates a token could invalidate the other copies); a read-only secret file is not enough for this option because the CLI may write the file.
**Exposure:** whichever option, a credential in a workspace is readable by the code that runs there; option A's token is narrower (inference only, revocable, no account refresh), option B's login carries the account's wider scopes.

**Decision (D92 item 1):** option A as the default **candidate** for the profile's `claude.auth`, because it fits the write-only read-only-file model, has a known lifetime and a smaller blast radius; **it does not ship as the default until items (2) and (3) are shown live in a throwaway profile**, and item (1) decides whether the D81 account-extension feature is offered with it. Option B stays selectable per profile as the documented fallback, and is the answer wherever
account plugins or connectors are needed. Until either is shown, the `default` profile carries no Claude authentication and nothing changes.

### 2.4 Applying a profile

- A profile change raises its `version` (every content change, a secret replace included). The **new workspaces** get the current version; the workspace record (`workspaces.json`) stores the `profile` name and the **`profile_version`** it was rendered from, as it already stores the template version (A1 section 2).
- A **running** workspace keeps what it was started with; the change applies **on restart**: the Bridge re-renders at start and the bind mounts are resolved by the daemon at that start (UNVERIFIED, checked by W7). The console shows, for each workspace, the profile and the version in use against the current one, and marks a workspace **stale** when they differ.
- **Expiry warnings.** The console and `cirak doctor` warn at **30 days**, at 7 days and at the day of expiry for a secret that has one; an expired secret is shown as expired and a workspace start that needs it is refused with a closed reason, never a half-start.
- A profile is **refused while a template or a workspace names it** at delete; there is no rename (a rename would silently re-point records).

### 2.5 Chat and MCP

`list_catalog` lists profiles by **name and description only** (bounded, redacted, never a path or a secret, as `description_for_chat` is for templates); workspace creation may name a profile from that list and from no other. Chat **cannot create, change or read** a profile or a secret: no tool takes a profile body or a value, and no answer returns one.
The `untrusted` template (A1 3.6) may name only a profile that holds **no secret**, enforced at create: anything mounted into a workspace is readable by the code that runs there, and an untrusted repository's code must not be handed a credential, whatever the egress list says. **Consequence of D90's wording:** an untrusted workspace gets no GitHub login and cannot push; that follows from this rule and is not a gap in "once for every new workspace".

## 3. Terminal-free operation

**The rule.** Every routine operation has a console path. The terminal is **break-glass**: allowed, but each use shows a console gap, and **a gap that forces a terminal for a routine operation is a defect of this rule**, tracked as a slice. Outside the rule: **installing and upgrading Cirak itself** and the first bootstrap of the console, which need a terminal (or the compose file) once.
"Console today" below is read from `main`; "slice" names the work that adds a path (TF1 to TF3 are **proposed names, not scheduled**).

| Operation | Console today | Slice that adds it |
|---|---|---|
| Workspace create | No: the Docker provider is not wired; MCP `create_session` for a root and the CLI only | TF1 (workspace pages and a create form on the console's write sockets), after W7 |
| Workspace start, workspace stop | No (the lifecycle manager exists without a console surface) | TF1 |
| Workspace delete | No (W6's delete is off by default, D67 Q2) | TF1, with the typed confirmation of `worker remove --delete-files` |
| Worker add | CLI (`cirak worker add`, with `--json` and `--gh-from`: #1449) | **console via D91** (below), then HP1 for the logins |
| Claude login | CLI prints the login command; the console shows nothing | HP1 and HP3 (a profile's Claude authentication, 2.3) |
| GitHub token setup | CLI prints the token page link (#1448, the CLI half) | HP1 (write-only form, 2.2) |
| Extension approval | **Yes** (rc.14: `/workers/<name>/extensions`, needs `console.extensions_socket`) | built; HP1 moves the approved set into the profile |
| Permission approval of a pending harness permission | No (ADR-040 part 1 is PROPOSED) | ADR-040 slices, not this record |
| Transcript | **Yes** (ADR-041: run strip, filters, search, right rail, live follow, the terminal-run tail) | built |
| Live terminal | Partial: the ADR-037 attach and the code-server terminal on the host; for a workspace the gate route of CS1 is built, the upstream and starting code-server in the container are not | the rest of CS1 (the upstream, the start), TF2 for a console terminal view |
| VS Code | **Yes** on the host (the "Open in VS Code" link, ADR-037); per workspace the gate route of CS1 is merged (A1 as-built CS1), without the upstream | the rest of CS1 |
| Profile and secret management | No (new) | HP1 |
| Health and expiry (doctor lines) | CLI `cirak doctor` only | TF3 (a console health page with the expiry warnings of 2.4) |

**Console via D91.** The worker add row reads, as D91 decides it (issue #117, 2026-12-20) and as ADR-040 section 12 of PR #1466 quotes it: "console via D91 (different-user deployments only), otherwise `cirak worker add`". D91 makes the console "Add worker" **a real write action, not a read-only guide**:
- it sits behind the ADR-040/D87 owner gate, with a dedicated 0700 write socket and gate route (`console.workers_socket`, the fourth `POST` template `/workers/add` of PR #1466, open), CSRF, one audit line per step, and the same single-writer rules;
- it is **enabled only where the Bridge runs as a different uid than the workers** (ADR-040's same-user refusal stays as it is). In the current `single_user` host deployment the button is **shown disabled with the reason**, and **the two links and the live login state** are the fallback; it becomes active in **container mode** (D89), where Cirak and the workers are different users;
- the self-restart is never inside the request: the action records the change, the Bridge answers **restart pending**, and the restart runs through **the existing restart path with a health check** (the upgrade path); the page polls for the result;
- it needs an **ADR-031 and ADR-040 amendment** in the same pull request (or a docs pull request first) and **two independent security reviews** (A and C) with mutants.
This record decides none of it: it lists the row, and the rules above are D91's words.

## 4. Resource targets

These are **targets, not promises**, to be **measured** in the W7 and CC1 evidence (the live-check runbook of section 1) and written next to the verdicts; **a missed target is a finding**, reported with its number, not hidden and not by itself a block on the gate of section 1.
- **Cirak container, idle:** resident memory under **64 MB** after the dashboard and gate have been idle for 10 minutes with no session (measured from the container's cgroup memory, not from the Go runtime's own counters). UNVERIFIED: no figure exists today.
- **A stopped workspace uses 0 CPU and no RAM:** it is a stopped container; it costs disk only. A pre-created pool (`ready_pool`) is stopped containers, so it costs disk, never CPU or RAM.
- **code-server runs only when opened and stops on idle:** started by the workspace agent on the first request through the gate, stopped after an idle time from the template. UNVERIFIED: CS1 forwards to an upstream the agent does not start yet.
- **Image and build-cache GC:** the T2 build cache and unused images have a size limit and a least-recently-used removal, with the limits in the template or the Bridge's configuration; the runbook measures that the cache stays under its limit after repeated builds.
- **Disk use is visible in the console:** per workspace (its `work`, `claude` and state directories against `disk_gib`), the build cache and the images, from what the Bridge can read of the daemon and the state directory. UNVERIFIED: whether the rootless daemon on this host reports per-container size cheaply.

## 5. Slices

New slices are named so they do not collide with W, H, K, U, TW, T, RG, VP, CS, AG, CC and KS. The W7 and CC1 live checks are the **gate** (section 1): HP slices are built and tested against fakes first and **ship only behind the gate**.

| Slice | Content | Acceptance | Does not ship |
|---|---|---|---|
| **HP1** | the profile store (`profiles.json`, the `secrets/` files), the console **write-only** forms through `console.profiles_socket`, the audit lines, the fingerprint, set-at and expiry display, `cirak config check` and doctor lines | tests with canary values (and the expiry warnings at 30, 7 and 0 days and the `cirak doctor` lines are tested): no route, response, error, journal or AUDIT-01 line ever holds a value; set, replace and delete work; no MCP tool schema has a secret or profile-body field; the same-user refusal; body and name bounds; the strict-file rules | the ADR-031 amendment for the fourth write socket (D92 item 5 chose a socket of its own, so there is no shared one) is its own reviewed change; without it HP1 does not ship |
| **HP2** | the template `profile` field (format 2, optional; an older Bridge refuses it as an unknown key, the safe direction), render at workspace create against the **fake daemon**, the read-only `/run/secrets` binds, `profile` and `profile_version` in `workspaces.json`, the stale marker, the `untrusted` rule, the closed settings key list, the git identity file | the fake daemon sees only read-only binds and no value in `Env`, `Cmd` or `Labels`; a profile change reaches new workspaces and a restart; a stale marker: a raised profile version marks a running workspace stale and a restart clears it; a missing profile and an expired secret are closed refusals; a render with no secret is byte-identical to today's create | **UNVERIFIED:** the bind source of the secret files when Cirak is itself a container (2.2), whether the rootless container user (a sub-uid of `cirak-ws`) can read a Bridge-owned secret file (tried as 0600 `cirak`, then 0640 with the group `cirak-wsx`, the shape of `settings.json`, then a tmpfs `/run/secrets` the Bridge fills through the Engine archive endpoint), `gh` with a read-only configuration directory, bind mounts re-resolved at restart; a profile with a secret does not ship without the first two |
| **HP3** | Claude authentication as decided by D92 item 1: the wrapper reads the token file and sets the child's environment; for option B the seeding of the workspace's `claude` directory | the token never appears outside the wrapper's child environment (a fake wrapper test and an exec-body test); option B's seed is mode 0600 and removed with the workspace | **UNVERIFIED:** `apiKeySource` is `none` under the token, a worker-profile run completes under it, account plugin sync under it, the login refresh and many copies of one login, and that the rootless container user (a sub-uid of `cirak-ws`) can read a Bridge-owned secret file, here the 0600 token file (shapes as in HP2: 0640 with the group `cirak-wsx`, or a tmpfs filled through the Engine archive endpoint); HP3 does not ship as the default until the first two are shown live and the file can be read |
| **HP4** | the OpenCode render: the closed schema, the secret references, the per-workspace `opencode.json` as a read-only 0600 file | a body with a widening key is refused; a reference to a missing secret is refused; the rendered file is never returned by any route; the file is the only place a key is inlined | **UNVERIFIED:** the path the pinned OpenCode reads its configuration from in the workspace and that it accepts the rendered file; HP4 does not ship until shown in W7 |

**Live-check steps these slices need** (to be added to the W7 runbook, `docs/runbooks/ADR-038-W7-live-check.md`, next to the probe container of 4.1, or to the A1 live-check runbook; **not edited here**, that file is PR #1453's):
1. as `cirak`, in the probe's state directory, make two small files of throwaway content: one 0600 owned by `cirak`, one 0640 with the group `cirak-wsx`; bind both read-only into the probe container and `cat` them there **as the image's user**; record **readable yes or no** for each shape (and the path's own traversal: the daemon user must reach the file through `<state_dir>/<id>`, which ADR-038 7.1 makes 0700 and the Bridge's);
2. if neither is readable, try a tmpfs at `/run/secrets` filled through the Engine API's archive endpoint with the container user's uid, and record it;
3. the other UNVERIFIED items of HP2 (`gh` with a read-only configuration directory, a bind mount re-resolved at a restart) as the same kind of one-line probes.
Never put a real secret in these files; a one-line throwaway string is the whole content.

W7 and CC1 are the gate, not slices of this record: W7's live checks and CC1's rootless-socket-only mount shown live, in `docs/runbooks/ADR-038-A1-docker-live-check.md`.

## 6. Threat model rows

Added to ADR-038 10.2 and 10.5 (the numbering of the rows there is not repeated here).

- **A secret mounted into a workspace is readable by the code that runs there** (a repository's build or test, a human in the terminal, the harness): same-uid, and as exposed as the egress list permits. Mitigation: a profile for an `untrusted` template holds no secret (2.5), least-privilege tokens, expiry warnings. **Residual:** a hostile build in a trusted template can read the credential its profile mounts.
- **The console write route is a new write surface.** Mitigation: its own socket (D92 item 5) and gate rules, the same-user refusal, bounded bodies, the audit without values. **Residual:** the proxy sees the body (2.2).
- **A free user layer widens the pinned settings.** Mitigation: the closed key list and no array merge (2.1).
- **A model sets a credential.** Mitigation: no MCP tool takes a secret or a profile body (2.5).
- **A secret in an exec body, a label, an argument or the Bridge's environment.** Mitigation: files and the in-workspace wrapper only (2.2); the fake-daemon acceptance of HP2.
- **A stale workspace keeps an old or a revoked credential.** Mitigation: the stale marker and expiry warnings; revocation is the account's, so a revoked token makes the harness fail closed.
- **One login copied into many workspaces.** Mitigation: option A as the candidate default; option B's exposure is stated (2.3). **Residual:** UNVERIFIED refresh behaviour.
- **The rendered `opencode.json` holds provider keys inline.** Mitigation: it is a secret file (0600, read-only, never returned, removed with the workspace).

## 7. Decisions (D92)

The maintainer answered the six DESIGN-QUESTIONs of the first draft on issue #117 (**D92**, 2026-12-21), all as recommended; the questions are kept as headings and the decisions are quoted from D92. They were DESIGN-QUESTIONs only until then; none is open.

1. **Which Claude authentication is the default of a profile?** **Decided (D92 item 1):** "Claude auth default candidate = option A (one-year `claude setup-token` token); the `default` profile ships it as default only after `apiKeySource` and a completed worker-profile run are shown live; option B (per-worker login) stays selectable and is the answer when account plugins/connectors are needed. Until then `default` carries no Claude auth."
2. **One GitHub credential per profile, or one per workspace?** **Decided (D92 item 2):** "One GitHub credential per profile; a different scope is a different profile named by a different template; no per-workspace secret override."
3. **May an `untrusted` template use a profile with a secret?** **Decided (D92 item 3):** "An `untrusted` template may not use a profile with a secret (enforced at create)."
4. **Is `profile` an optional key of format 2, or does it need format 3?** **Decided (D92 item 4):** "`profile` is an optional key of template format 2."
5. **A fourth console write socket, or profiles and worker add on one?** The options were (a) one socket per surface (projects, extensions, workers and profiles: four) or (b) profiles and worker add share `console.workers_socket`. **Decided (D92 item 5):** "A separate console write socket for profiles (`console.profiles_socket`), one socket per write surface." That is option (a).
6. **Does D89 change anything on macOS and Windows?** **Decided (D92 item 6):** "macOS and Windows stay host-binary only; container mode is Linux-only; document it once the gate is met." The documentation is not part of this record: it is written when W7 and CC1 are shown live (section 1).

## 8. Facts and their sources

- **Claude Code authentication** (read-only fetch of https://code.claude.com/docs/en/authentication on 2026-12-20, output treated as data): the one-year token of `claude setup-token`, not saved anywhere, set as `CLAUDE_CODE_OAUTH_TOKEN`, for CI and scripts; the plan requirement; the seven-step precedence with this variable fifth; "can't establish Remote Control sessions"; the claude.ai connectors it can't fetch; Linux credentials in `~/.claude/.credentials.json` mode 0600 (under `CLAUDE_CONFIG_DIR` when set); `ANTHROPIC_API_KEY` handling. **Not on the page:** a statement about account plugins, a token expiry field, the words "scoped to inference only".
- **Repository facts** (main `0bb2449`): `internal/adapters/claudecode/state.go` (the `api_key_source` init check, `i.APIKeySource != "none"`); ADR-035 3.4 and E28 (settings arrays merge across scopes) and E30 (`CLAUDE_CONFIG_DIR`), section 11 (D81 approved set); ADR-038 7.3 (the container flags, the read-only `settings.json` and `/run/secrets/opencode` mounts), 7.4, 14; A1 sections 1.1, 1.2, 2, 3.6, 4, 7 and the as-built notes VP1, CS1, CC1, AG1; `docs/deploy/CONSOLE.md` (the write sockets and the keys `console.projects_socket` and `console.extensions_socket`); `docs/runbooks/ADR-038-A1-docker-live-check.md`; ADR-031 invariant 1 and its amendments; ADR-040 3.3 (the write route) and its status PROPOSED; ADR-041 (the transcript view); rc.14 notes of the extension approval.
- **Open at the time of writing** (not facts about `main`): #1448 and its pull request #1449 (worker add with links and reused logins; the CLI half) and PR #1466 (D91: the console half, stacked on #1449, `console.workers_socket`, ADR-031's fourth template and ADR-040 section 12), both under review. CS1 (#1419), AG1 (#1402) and the terminal-run tail (#1378) are merged on `main`; the A1 as-built notes are the reference for what each built and did not.
- **D89 and D90** are quoted from the maintainer's decision on issue #117 of 2026-12-20 as given in the task; their reasons about Coder are not re-checked here.

## 9. Consequences and limitations

- **Docs only.** No code, no default, no key, no workflow and no D-item changes; the host binary stays what ships until the gate of section 1 is met, and the CC1 files stay experimental, not supported, not shipped.
- **Nothing was run.** Every claim about Claude Code, OpenCode, `gh`, the daemon's bind behaviour and the memory figures is either from the page cited in section 8 or **UNVERIFIED** with a slice that does not ship without it.
- **A larger console.** Profiles, secrets and the workspace pages add write surfaces to a console that was read-only; each has its own review and its own audit, and its own socket (D92 item 5), and the amendment of ADR-031 for HP1 is not part of this record.
- **The credential problem is not solved, only bounded.** A credential mounted in a workspace is readable by the code in it; this design makes it one place to set, write-only, expiring and absent from templates, Chat and the Bridge's environment, and says where the residual risk is (section 6).
- **The numbers of section 4 are targets** to be replaced by measurements; nothing here promises them.

## 10. As built: HP1 (task #1472)

**What exists.** `internal/profiles` (the store), the Bridge's profiles socket (`cmd/cirak/profilessocket.go`), the gate's two templates and `console.profiles_socket`, the **read-only** dashboard pages `/profiles` and `/profiles/{name}` (no form and no script in this build, see DESIGN-QUESTION 1), the profile list in `list_catalog`, and the lines of `cirak config check` and `cirak doctor`. **Nothing is rendered into a workspace** (HP2), no template has a `profile` field, and no default changes: with `workspace.state_dir` or `console.profiles_socket` unset nothing exists.

- **Store.** `<workspace.state_dir>/profiles/` (0700, the Bridge's uid) with `profiles.json` (0600, strict: format 1, no unknown or duplicate key, at most 256 KiB, 32 profiles, 16 secrets each; opened `O_NOFOLLOW`) and one file per secret under `secrets/<profile>/<name>` (0600, written `O_EXCL|O_NOFOLLOW` under a temporary name and renamed). A change is one atomic rename and raises the profile's `version` by one; the profile `default` always exists. **No function of the package reads a secret file** (a test scans for it); the value is never in a return value, an error (errors are closed words), a log or `profiles.json`. The fingerprint is the first 4 bytes of SHA-256 over a per-store random salt and the value (8 hex).
- **Fields (closed).** description (200), the default Claude model (the one key of the closed list of 2.1), git user name and email. The OpenCode body, the apply rules, the stale marker and the template field are HP2 and HP4. The check "an identity equal to the operator's own global git identity is refused" needs the host's git configuration, which this slice does not read: **not built**.
- **Console.** The write path is the gate's two templates and the Bridge socket (a fields body guarded by the profile `version`: a stale body is `409`; a secret body: set, replace, delete, an optional expiry date). **The pages are read-only in this build** (name, description, model, git identity, per secret: name, fingerprint, set-at, expiry; never a value) and say so, with the reason when the Bridge reports a same-user or unknown-owner deployment: **the forms and their script are not shipped**, because the script would break the D34 sum (DESIGN-QUESTION 1). Audit (`profile_change`, source `console_socket`): operator, profile, secret name, action, outcome, fingerprint and version; **never a value**.
- **Chat.** `list_catalog` returns `profiles` (name and description; a description with a path separator is blanked); this is an **additive output field**, so `internal/mcp/testdata/tool_contract.golden.json` gains exactly the `profiles` property of the list_catalog output (the 21 tools and every input schema are unchanged). No tool takes or returns a secret or a body, and no MCP code calls a store writer (tests).
- **Expiry.** `cirak config check` and `cirak doctor` warn at 30 days, 7 days and on the day, and for an expired secret; the page marks the same states. A workspace start refusing an expired secret is HP2. **A requirement of HP2** (review #1485 P3-5): the code that finally reads a secret file must `Lstat` and `O_NOFOLLOW` it, check the owner and the mode of the file and of `secrets/` and `secrets/<profile>`, fail closed, and come with tests for each; the pin `TestNoCodeOfTheStoreOpensAFileForReadingButTheRecord` will then have to name that one reader.

**DESIGN-QUESTIONs raised by HP1.**
1. **The 32 KiB sum of the page scripts (D34).** The sum is 32 750 of 32 768 bytes on `main`: any new page script breaks it, and D34 is the maintainer's (ADR-041 section 6 item 3 and Q5: the D34 test passes unchanged). This change does **not** raise the cap and names **no** exception: it ships **no profile script**, so the pages are read-only and the write forms wait for the answer. Options for the maintainer: raise the sum (one explicit D34 amendment), allow one named exception, or let an existing page script carry the profile forms (it would have to shrink first). Review #1486 suggested an explicit amendment (for example 40 KiB). *Open.*
2. **The profile store and a single_user Claude worker (review #1485 P2-1).** In `harness.claude.mode single_user` a worker's Claude CLI has the Bridge's own uid, so the 0600 secret files and the profiles socket are reachable by it whatever their modes. This change adds `console.profiles_socket`'s directory and `<workspace.state_dir>/profiles` to `claudeDenyList` (a worker run is denied both, and an `acl.roots` entry that holds either is refused; `profilesdeny_test.go`). **What stays open and is the maintainer's** (it may change D90): whether the Bridge must also refuse the key (or the forms) while any Claude worker shares its uid, by the D91 rule of PR #1466 (`workersUIDGate`) once that lands, or by refusing `console.profiles_socket` in `single_user`. **Residual until answered:** the same-user word asked by `profilesService.ownerGate` is about the OpenCode listener only, so on a host with a separate OpenCode user and a `single_user` Claude worker the deny list is the only protection, and it covers the Claude CLI's own file access, not a process that ignores it.
3. **DESIGN-QUESTION 5 of the first draft was answered by D92 item 5** (2026-12-21): a socket of its own, `console.profiles_socket`, one socket per write surface. HP1 is as decided and its ADR-031 amendment stands as written. **D92 item 4** (`profile` is an optional key of template format 2) is what HP2 builds; HP1 added no template key.

**Not done and UNVERIFIED.** The ADR-031 amendment is part of this change and **needs its own security review** (A2 section 5: without it HP1 does not ship). No live system was contacted: the same-user rule is tested with fake kernel tables, the socket with a real Unix socket in a temporary directory, the page with fakes; no browser was available, so the forms were not clicked. PR #1466 (D91) adds `console.workers_socket` in the same files: whoever merges second resolves the key count, the route pins and the gate options. The salt is kept in `profiles.json` (not secret; it only keeps a low-entropy value from being guessed from a fingerprint).
