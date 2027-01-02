# ADR-038 Amendment A19: OpenCode in a project's container with any model, and VS Code on an agent (D264): a design note

Date: 2027-01-02. Status: **PROPOSED (task #3178, a note: no code, no default changed, no D-item changed).** D264 on #117 puts three things in v0.1.0: (1) OpenCode runs on a project in its own container, like Claude Code
(this ends D95 item 3, `workspace_opencode_not_wired`); (2) any model the person has an account for, not DeepSeek alone, named per agent and per prompt; (3) VS Code in the browser on an agent's workspace.
**Evidence:** read from `main` at `707af046` (the code, `docs/STATE.md`, `docs/deploy/EDITOR_LIVE.md`, ADR-038 A2, A3, A4, A5, A15, A17). Nothing was run: no daemon, container, OpenCode, code-server, browser or live Bridge was
contacted, and no key or harness file was read. What no code here shows is **UNVERIFIED** and says which probe would settle it.

## 0. The short answer

1. **The three are one road with three stretches.** OpenCode already has half of it: a relay that reaches port 4096 in a container (A3 UP1, UP2), a password per workspace, a forwarder socket, an `ocroute` router, the profile's
   OpenCode body with provider keys as write-only secrets (A2, A4 section 5), the egress proxy that opens only the hosts a template names, and a per-prompt `model` for OpenCode sessions on the host. **Nothing in production turns it on**
   for a project: `cmd/cirak` never sets `OpenCodeConfig`, so `openCodeFor` is false, no forwarder opens, and `create_session` refuses OpenCode on a templated root (`create.go`, D95 item 3).
2. **The four things that are missing for OpenCode on a project:** the OpenCode **program** in the container (the worker image and the parts volume have none), the **switch** (`OpenCodeConfig` with `ExecRelay`, after the W7 probes of exec
   behaviour), the **project path** (a session by project and agent name, own branch and directory: today only the Claude path makes those), and **hosts for a model's account** in the egress proxy (today only Claude's two).
3. **Any model** is mostly built for the host (the list `harness.opencode.models`, the per-prompt `model`, `get_harness_capabilities`); what is missing is the list **from the provider** instead of typed by hand, and the hosts.
4. **VS Code** needs the three pieces `EDITOR_LIVE.md` names (code-server on the parts volume; the gate's workspace surface and a host per workspace; the keys). For ONE person on ONE server the host design stays the safe one (section 4).
5. **Three questions change the plan** (section 7, each with my answer). The work is in **eight parts** of one PR each (section 6); the first that is useful alone is part 1.

## 1. What is built, on, off or not built (read from the code)

| Piece | State | Where |
|---|---|---|
| A3 UP1 `cirak-ws-run relay <port>` (ports 4096 and 8080 only, 125 for anything else) | **Built, used by code-server's relay only** | `internal/workspace/wsrun/relay.go` |
| A3 UP2 `OpenCodeConfig.ExecRelay` / `CodeServerConfig.ExecRelay` (the exec relay as `Upstream`) | **Built.** Code-server: **off** unless `workspace.code_server_exec_relay=1`. OpenCode: **not built into the wiring** (nothing sets `OpenCodeConfig`) | `internal/workspace/docker/upstream.go`, `cmd/cirak/workspaceruntime.go:305` |
| The forwarder socket per workspace (0600, `SO_PEERCRED`, 64 connections, no port) and the password per workspace (64 hex, 0600, never an argument) | **Built, idle** for OpenCode (`openCodeFor` false) | `forwarder_linux.go`, `opencode.go` |
| `ocroute` (one OpenCode client per workspace endpoint; a session to its workspace) | **Built as a package**, not constructed for workspaces | `internal/workspace/ocroute` |
| The container body for OpenCode (`opencode serve --hostname 0.0.0.0 --port 4096`, the proxy as its only way out) | **Built, UNVERIFIED** (the flags and how the password is read; W3 DESIGN-QUESTION 3) | `opencode.go:183` |
| The OpenCode program in the container | **Not built.** The worker image and the parts volume carry none (`deploy/cirak-worker/README.md`: "no OpenCode"); `cirak workspace apps build` puts `cirak-ws-run`, `cirak-ws-agent` and the operator's own `claude` | `workspaceapps.go` |
| The profile's OpenCode body (`opencode.json`: providers, models, agents; keys as secret references), rendered per workspace as a 0600 file | **Built** (A2 HP4); whether the container reads the file is **UNVERIFIED** | `profilesrc`, `profile.go` |
| Provider keys in the console: a row per provider, **Set the key**, **Add a provider** from a closed list of **four** (`anthropic`, `openai`, `openrouter`, `google`: `providers.go`) | **Built** (A4 section 5, CN6) on the profile page; **a custom provider is a proposal of A4, not in the list** | `internal/dashboard/profiles.go` |
| The egress proxy: an allow list of exact host names; for a template with `claudecode` the two Claude hosts, then the template's own `egress` | **Built, on** when `workspace.egress_proxy_image` is set; an `opencode`-only template **with no `egress`** gets **an empty list and the proxy exits** (`ProxyHosts`; `proxy.go` refuses an empty list) | `opencode.go:71`, `egressproxy` |
| `create_session` with `project` | **Built for Claude Code only**: the project's workspace defaults to `claudecode`, an OpenCode create on a templated root is refused `workspace_opencode_not_wired` | `create.go:641,697` |
| A per-prompt `model` and a per-agent `model` | **Built**: OpenCode takes an exact `provider/model` of `harness.opencode.models`; Claude takes one of `harness.claude.models` | `tools.go:55`, `adapters/opencode/client.go:391` |
| The provider's own list of models (`GET /config/providers`) | **Client built** (`ConfigProviders`); used for the host's capabilities, not for the allowed list | `adapters/opencode/routing.go:261` |
| code-server: the start on the first connection, the idle stop, the socket per workspace, the button | **Built, off by default** (relay key and `apps.code_server`); **nothing serves the route** (`console.CodeOptions` is never built) | `codestart.go`, `codeserver.go`, `codegate.go` |
| code-server's tree on the parts volume | **Not built** (DQ-3 open) | `EDITOR_LIVE.md` section 1 |
| A5 host per workspace (`code--<label>.<ws domain>`, ticket, `__Host-` cookie) | **Pieces** (PT1-PT5 as libraries); PT6, PT7, PT8, PT12 **not built** | A5 section 8, `EDITOR_LIVE.md` |
| Idle stop, upgrade of a container (A15), the console's workspace pages, publishing a branch, archive | **Built and on for Claude workspaces**; harness-blind in the provider (the container, not the harness); the OpenCode side of each is **not read to the end** here | `wslife`, `remake.go`, A6 |

## 2. OpenCode on a project: what already works on a path, and what is only for Claude Code

| Step of the road | Claude Code in a project's container | OpenCode in one | What it needs |
|---|---|---|---|
| Create by `project` and agent name, own branch and directory, several agents in one container | **Works** (seed, `WorkDir`, one workspace for the project, an agent directory for each name) | **Refused** | the create path for `opencode` on a bound root: the same workspace and directory, a session made by the workspace's OpenCode (`POST /session?directory=<agent dir>`); one OpenCode serves several directories (an instance each: **UNVERIFIED**, probe 2) |
| Prompt, wait, result, interrupt, permission | **Works** (spawner in the container) | **Host only.** The Bridge's `Client` is one per server; a client per workspace endpoint is `ocroute`, not constructed | `ocroute` wired behind the forwarder; the permission relay (ADR-024) reads the workspace's native server |
| Diff (per turn and of the agent's lines), `publish_branch` | **Works** (`git` in the workspace through exec; ADR-022 A3, A5) | **Not shown to work**: git runs in the container, so the agent's lines and the publish should be harness-blind; the per-turn diff is OpenCode's own summary (TRUTH-1 item 2 applies) | a test of each on an OpenCode agent; no new mechanism expected |
| Archive, delete, idle stop, upgrade of the container | **Works** | idle stop, upgrade: harness-blind (the container); **archive** of an OpenCode session in a workspace: the overlay label is by session id: should work; **UNVERIFIED** | one probe each |
| Console pages, live map | **Works** for Claude rows | the rows come from the Bridge's one `Client`; per-workspace sources needed | the same `ocroute` feed into `dashsource` |
| Model per agent and per prompt | Claude: list `harness.claude.models` | host: exact `provider/model` of `harness.opencode.models` | the same list, now per project (section 3) |

**What can run before anything else.** `ocroute`, the forwarder and the relay are built and tested with fakes; what is not known is how a real rootless daemon behaves (W7 step 3: does it end an exec's stdin on close, how many relay execs a page load makes).
That is probe 1; it is also the probe of the VS Code relay, so it is paid once.

## 3. Any model

- **Accounts.** The person adds an account on the profile page (A4 section 5): the provider from the closed list of four (`anthropic`, `openai`, `openrouter`, `google`; **a custom provider is a proposal of this note and of A4 section 5, not built**) and the key, **written once and never shown**; it is a write-only secret of the profile,
  referenced from the OpenCode body, rendered into a 0600 file per workspace (A2). The same account feeds OpenCode on the host (the profile's body is the source for both; the host server reads its own configuration today: **I found no code that carries the profile's accounts to the host's
  OpenCode** (UNVERIFIED: a read of the host setup script would settle it); without it "the same account" is two entries).
- **Which hosts the proxy opens.** Today: Claude's two, plus the template's own `egress`. For a provider's account the hosts are **a static table in the source, one row per provider of the closed list** (**only the provider's exact model-API host**, never a general cloud API host or a shared domain such as the `*.googleapis.com` family: a host that serves many products is an exit for more than a model), opened
  **only** for a workspace whose profile holds a key for it, and shown to the person before the key is saved ("this lets workspaces of this profile reach `<host>`"). A custom provider's host is **typed by the person** (second yes, shown in full, exact
  name, no wildcard). The proxy's list stays exact host names (`ParseAllow`). **Fix needed (part 3):** an `opencode`-only template with no `egress` must get the hosts of its accounts, or the proxy exits empty (today's `ProxyHosts`).
- **Where the list of models comes from.** From the provider, not by hand: the OpenCode server answers `/config/providers` (client built). The list is read **once per account** (when it is added, and on the person's "refresh"), held in the Bridge's
  state, shown as a choice; the allowed models (`harness.opencode.models`) become a per-profile **choice from that list** (class second yes: a longer list widens what agents may spend). Until the list can be read (no daemon, a bad key) the page says so
  and keeps the last list; nothing is typed by hand except a custom provider's model id.
- **Default per project, per agent, per prompt.** Default: a field of the project (the project's limits page already holds per-project values). Per agent: the `model` of `create_session` (exists). Per prompt: `send_prompt model` (exists). A name that is not in the allowed list is refused
  with the closed words of today.
- **What is not decided by this note:** prices and budgets (usage is declared by the harness: `declared usage` is shown as declared, never as a bill).

## 4. VS Code on an agent

The three missing pieces of `EDITOR_LIVE.md` in the smallest safe form for **one person on one server behind his proxy (one DNS name and a certificate he makes once)**:

1. **code-server on the parts volume.** `apps build --code-server FILE` (the operator's own archive of an upstream release, its sha256 named, the tree checked like the others: no link, no set-uid, at most 20,000 entries and 4 GiB), the pin in the template. Closes DQ-3. **Risk (UNVERIFIED):** the standalone tree carries symbolic links; the builder must refuse or flatten them.
2. **The way in.** The host design of A5: `https://code--<label>.ws.<domain>/`, **one wildcard record and one wildcard certificate** (DNS-01), a ticket from the console host, a `__Host-` cookie per workspace host. Slices PT6, PT7, PT12 and PT8, in A5's order.
   **Why not the path design** (`/w/<id>/` on one origin) even for one person: a process in workspace A that serves a page at that origin can drive the editor of workspace B (its terminal) with the person's cookie. With one person's workspaces it is still a way from one agent into another's container, and agents of
   other makers' models are the reason to have one container each. The host design costs the wildcard; I keep it.
3. **The keys and the check.** `console.ws_domain`, `ws_login_host`, `ws_key_file`, `ws_console_cookies` (PT12) and one `cirak config check` line that says the first missing piece in words.
   **What he must do by hand, plainly:** (a) one wildcard DNS record `*.ws.<domain>` to his Traefik host; (b) one wildcard certificate by DNS-01 (an API token of his DNS provider, scoped to that sub-zone, put in a secret by him); (c) two flags of his oauth2-proxy (`__Host-` cookie names); (d) one router in Traefik with a header middleware (the text is printed by Cirak, section 6 part 8); (e) the extension gallery decision (egress: allow the gallery's host or have no extensions).
   Everything else (the template, the pin, the keys' check) is Cirak's and is written by the first install.

## 5. Security: what stays refused, what is new

- **An agent of another maker's model** runs in its **own workspace container** with the egress proxy as its only way out and **only the hosts of the accounts of its profile**. It can reach: `/work`, its own `/run/secrets/*` (its profile's provider keys), its network's proxy. It cannot reach: the Bridge's sockets,
  other workspaces' directories (ACLs of `PinDirs`), the gate secret, the ws key.
- **Keys between agents of one container.** Several agents of one project share **one container** and so one rendered `opencode.json` with **every key of the profile**: an agent of one model can read the key of another provider. That is the same as Claude workspaces with a profile
  that holds a token, and it is the reason a **profile** is the unit of trust: one profile, one set of accounts, one container per project. The note does not add a finer wall; if the person wants one, it is a second profile and so a second container. **DQ for the desk:** refuse two agents with different
  provider accounts in one container? (recommended: not needed in v0.1.0; say it on the page).
- **Prompt injection to the editor.** A page or a file an agent reads can tell the agent to write a file that the editor then shows (a task list, a markdown preview with script): code-server's webviews are sandboxed by the host design's own origin per workspace, which is why section 4 keeps it. The editor's **terminal runs as the container's user and
  reads every secret of the profile** (A1 CS2-DQ-A): a person at the console is trusted with the profile; it stays so, and the button's page says it.
- **Stays refused:** a published port (loopback included; `CheckNoPorts`), an `opencode` workspace with `rights: work` (D121: provider keys readable by the shell), a host in the proxy's list with a wildcard, a key in a chat, a tool or a log, the editor's `/proxy/` and `/absproxy/` (A5 6), a public port while the editor is reachable (A5 DQ-P6).
- **One server, one password, every agent of the container (P2-1 of #3194).** All agents of a project share **one container and one OpenCode server** (section 2). The server's password is in `/run/secrets/opencode`, and the agent's own user reads `/run/secrets`
  (UNVERIFIED: probe 2). An agent that reads it has the **whole HTTP API of that server**, not only its own session: it can **answer its own pending permission** (so the Bridge's `reject_only` default, ADR-024 and ADR-024 A2, and the rule that the agent never approves native permissions, do not hold against
  it), read, prompt, stop or approve **a sibling agent's session**, and possibly change the server's own permission configuration (UNVERIFIED). **The Claude Code path has no counterpart:** its runs are spawned by the Bridge's side, and the agent never holds a credential for a control plane.
  This is the weakest wall of this note and it is named as such: the forwarder's 0600 socket and `SO_PEERCRED` keep everyone but the Bridge out of the **Bridge's** way in, and do nothing against the agent that is **inside** with the password.
- **Every LLM API host is an exit channel for data.** An agent's prompt, its files and what it reads can be sent to any host in its proxy's list. It is true today for Claude's two hosts; each account of a profile adds one. The list is short and exact on purpose, and the page that adds an account says which host it opens (section 3).

**DESIGN-QUESTION DQ-A19-1 (for the maintainer; my proposal first):** how is an agent kept from the server's control plane?
(a) **one OpenCode server, or one password, for each agent** (several servers in one container on different ports, or a server per agent directory with its own password): the strongest wall that keeps one container; more processes, more ports inside, the relay port list (`RelayPorts`) grows;
(b) **the password where the agent's uid cannot read it** (the forwarder alone holds it, and the server takes it from a file or environment of a process the agent cannot read): needs an OpenCode start that reads the password from a place other than a file in `/run/secrets` (UNVERIFIED, probe 2), and the server listens on the container's network, where the agent's own processes can also connect (UNVERIFIED: whether the server refuses a connection without the password is what probe 2 asks): **(b) alone may not be a wall**;
(c) **one OpenCode agent per container in v0.1.0** (several Claude agents may share a container; an OpenCode agent gets its own): no new mechanism, the wall is the container, cost is more containers and the "several agents in one container" of D264 item 1 is kept for Claude only.
**My proposal: (c) for v0.1.0, with (a) as the later step**; (b) is not offered alone. The choice is his. The earlier question (agents with different provider accounts in one container) stays with the desk; (c) would make it moot for OpenCode.
- **Said on the page:** until the choice is made, the page of an OpenCode agent says that the agents of its container can reach each other's sessions.

## 6. The work in parts (one PR each; the first that is useful alone is 1)

| # | Part | Useful alone? | Needs from the maintainer |
|---|---|---|---|
| 1 | **Models from the provider, choice per profile, the hosts table** for OpenCode **on the host** (the list read once per account, the allowed list as a choice, the hosts table for the accounts, **read by the host's OpenCode and shown to the person**; the proxy's list for a workspace profile comes in part 3) | **Yes**: "any model" works on the host's OpenCode and is shown | an account key per provider he wants to try (typed by him in the console, never in a chat) |
| 2 | **`apps build --opencode FILE`** (his own copy or a pinned release, sha256), the template's `apps.opencode`, the start probe `opencode --version` | with 3 only | the answer to question 1 |
| 3 | **The switch:** `OpenCodeConfig{ExecRelay}` in the wiring behind `workspace.opencode_in_workspaces`, the probes of exec behaviour, `ocroute` built for workspaces, **and the container proxy's fix: the accounts' hosts in the allow list of an `opencode`-only template** | with 2 | a server with a rootless daemon for the live probes (W7 step 3); the same probes serve part 6 |
| 4 | **Create by project and agent** for `opencode` (the same workspace and agent directory, a session by the workspace's OpenCode, ends D95 item 3), prompt, wait, result, interrupt, permission | with 2 and 3 | his yes to end D95 item 3 in the release notes |
| 5 | **Diff, publish, archive, idle stop, upgrade, console pages and the live map** for OpenCode agents (mostly tests; the sources per workspace) | with 4 | none |
| 6 | **code-server on the parts volume** (`apps build --code-server`) and the relay switched on for a template | no (nothing opens yet) | the answer to DQ-3 (which release) |
| 7 | **PT6, PT7, PT12, PT8**: the provider's ports, the gate's workspace surface, the keys and `config check`, the editor on its own host | with 6 | his DNS and certificate (section 4 a, b), his proxy flags (c) |
| 8 | **The printed text** (Traefik router, cookie flags, the checks as a script he runs) and the first install carrying what 1 to 7 need | yes, as text | a server to read it against |

**What the clean install (#3109) must carry for it:** nothing new for part 1; for 2 to 5 the parts volume built with `--opencode` and `workspace.opencode_in_workspaces` in the written configuration (as `--claude-binary` does today); for 6 to 8 the wildcard keys and the code-server tree, each named in "what it will do" before it is done and removed by `undo`. The install already pulls the worker and proxy images, states the daemon's map and delegates the cgroup controllers.

## 7. The three questions that change the plan (with my answer)

1. **Where does the OpenCode program in the container come from?** (a) His own copy, like Claude Code (`--opencode FILE`), (b) a pinned upstream release that Cirak fetches and checks by sha256. **My answer: (a), with (b) added later as a helper.** It is the same trust as Claude's, needs no licence reading, and part 2 is small; OpenCode is open source, so (b) is possible, but pinning a third party's release is a decision he should take once.
2. **Which hosts may a model's account open in the proxy?** **My answer: a static table, one row per provider of the closed list, opened only for a profile that holds that provider's key, shown before the key is saved; a custom provider's host typed by him (second yes).** The alternative (he types every host) is safer and slower and will be wrong for providers with several hosts.
3. **VS Code: the host design (wildcard DNS and certificate once) or the path design (one origin, no wildcard)?** **My answer: the host design**: one agent's page cannot drive another agent's terminal. He does two things by hand once (a wildcard record and a DNS-01 certificate); the path design would be a release earlier and is named in `EDITOR_LIVE.md` so the choice is his.

## 7b. Parts 2 and 3 as built (OC-C1, task #3201)

`apps build --opencode FILE` (with `--opencode-sha256`), `apps.opencode` with the start probe `opencode --version`, the switch `workspace.opencode_in_workspaces` (class second yes), the container proxy's table of model hosts (`internal/workspace/docker/modelhosts.go`; each row names the vendor's page it was read from; only for a profile that holds the key; an `opencode`-only template with no host is refused, `workspace_no_model_host`), and the refusal `workspace_opencode_one_agent` (D266 point 1). Not built here: `ocroute` for workspaces (it needs an agent's own container: part 4) and the first install's flag (part 8). Probe 1 is stage 10 of the first-install trial; probe 2 and the relay count per page need the program and an account key.

## 8. Limits

Read from `main`; line numbers move. No live system and no OpenCode, code-server or daemon was run; probes 1 (exec behaviour of a rootless daemon), 2 (one OpenCode server, several directories; **can the agent's user read the server's password, and is the permission endpoint open with it, and may the server's permission configuration be changed with it**) and 3 (the pinned code-server's links and its `/proxy/`) are the ones that can change this note. Part 5's rows are "should work" from the design, not from a test: part 5 is where they become tests. The per-agent OpenCode permission
flow (ADR-024) and the live map's per-workspace sources were not read to the end. Model names and provider hosts are **not** listed here on purpose: the table of part 1 is written from the vendors' own pages when it is built.
