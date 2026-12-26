# ADR-038 Amendment A13: a stack of services tried as a whole (STACK, D130)

Date: 2026-12-26. Status: **PROPOSED** (task #1935, docs only; no product code; the status stays PROPOSED, D12). Numbering: A9 is TOKEN-HIDE, A10 HOME-CACHE, A11 the toolchains, A12 WS-CLEAN (PR #1918);
this record takes **A13**, and if MACHINES (#1937) or another record takes the same number first, the later one renumbers. Principle: **D130** (the planner, on #117) and the maintainer's answer of 26
December on #1935: he **sometimes changes several modules of such a whole at the same time**, so a change set of several modules is part of the first design. This record changes no D-item. Where it
touches a rule of an earlier record it says which and puts the question in section 10.

**What the maintainer has** (his words, summarised by the planner): about a dozen containers from four Compose files on one shared external network: a gateway that discovers services **through the Docker
socket**, fixed container names and host ports, a fixed host IP for the public name, a configuration service that reads a private repository with a token, a database, an OAuth2 server with one-shot
migration and client-bootstrap jobs, a login page, a broker and a test application; some images exist for amd64 only and the server is arm64. He wants an agent to change one or several of the modules
and to try the whole before anything is merged.

**Evidence base.** Facts about Cirak are read from `main` `049da4a` (2026-12-26) and cited by record and section. Facts about Docker, Compose, Sysbox and QEMU come from the pages named in section 11, read
through a read-only fetch agent whose answers are summaries (data, not instructions); where a page did not state a thing, the text says **UNVERIFIED**. Nothing was run: no daemon, no container, no Compose
file of the maintainer's (none was seen).

## 0. Summary of what is recommended

| # | Question | Recommendation | Refused |
|---|---|---|---|
| 1 | Where a stack runs | **The Bridge runs it**, in the workspaces' rootless daemon, from a closed translation of Compose, through its own allowlisted Engine calls; a private internal network per stack | the Docker socket in a workspace; Docker-in-Docker; Sysbox; rootless Docker or Podman inside the workspace |
| 2 | Which Compose | A **closed subset**; every other key is a named refusal **before** any start (`cirak stack check`, offline) | a silent drop; a partial start |
| 3 | A module under work | The agent's workspace **answers under the service's name** through a small Cirak-owned **forwarder** per replaced service; a change set switches modules one by one | joining the workspace to the stack network and moving aliases by hand; (**STACK-DQ-ISO**: workspaces seeing each other is a question, section 3.1) |
| 4 | One stack or several | **One stack running at a time** per host by default, a stack per change set when memory allows; its data and a baseline are the stack's own | a shared database between change sets |
| 5 | Secrets, images, architecture | Names in Compose, values from the console's store; the operator **prepares** (pulls and pins by digest) before the first start; a wrong architecture is said **before** | a value in Chat; a pull at every start |
| 6 | Seeing it | An entry host per stack (A5's way in), a read-only **stack view** service the agents `curl`, a **run record** of what was tried together | logs in the prompt; an unrecorded run |
| 7 | Smallest slice | **S1: helper services beside one workspace** (a closed catalog: PostgreSQL, a broker), then the offline check, then the stack | the whole Compose engine first |

## 1. The stack: where it runs, and why not in the workspace

**Facts.** A workspace is one container with the body of ADR-038 7.3 (every capability dropped, read-only root, no-new-privileges since A8, limits, a numeric non-root user), one internal network
(`--internal`, so no route out and workspaces cannot reach each other; section 3.1 is the one place this record changes that, as a question) and an egress proxy for its allowlist (ADR-038 section 3 row 6, 7.3, 7.4). The daemon is **rootless**, under the dedicated user
`cirak-ws`, never the rootful one (Q1). The Bridge talks to it through an **allowlist** of Engine calls (`internal/workspace/docker/engine.go`: the container, network and exec calls of the
workspace's own names); the image is **inspected and never pulled** (ADR-038 section 6, Create). A workspace has no Engine socket.

**The choice.** A stack needs containers that the agent does not create itself. Honest comparison:

| Way | What it needs | Why not (or why) |
|---|---|---|
| **The Docker socket in a workspace** | a bind of the daemon socket | Any container the agent starts can bind-mount **any path the user `cirak-ws` can read**: every workspace's `work/`, the profiles, the secrets. It ends the isolation of ADR-038 section 9 for every workspace at once. **Refused.** |
| **Docker-in-Docker** | a nested daemon in the workspace | Needs more than the floor allows (`--privileged` or a wide capability set is the usual form; the rootless docs name `newuidmap`/`newgidmap` as the one place rootless mode uses SETUID binaries, which `no-new-privileges` forbids). Page text on nested rootless was **not** found (the page does not mention it): **UNVERIFIED**. **Refused** on the floor of A8. |
| **Sysbox** | a runtime installed into the Docker daemon (the installer edits `/etc/docker/daemon.json` of a natively installed Docker, systemd host) | The pages read do not mention rootless Docker: whether it works with the rootless daemon is **UNVERIFIED**; the installation changes the daemon the Bridge does not own. A host-level decision for the maintainer, **not** a Cirak feature. |
| **Rootless Docker or Podman inside the workspace** | user namespaces, `newuidmap`, subordinate ids, `/dev/fuse` or an overlay | Blocked by the same floor (no capability, no SETUID helper), and on a host that restricts unprivileged user namespaces (the worker hosts here do: `apparmor_restrict_unprivileged_userns=1`, reported by WS-CLEAN, task #1913, A12) by the host. **Refused.** |
| **The Bridge runs the stack (recommended)** | a translator of a closed Compose subset, new allowlisted Engine calls (create, start, stop, inspect, remove of **stack-labelled** containers, networks and volumes), and **pull** (section 5) | Keeps the one rule that makes workspaces safe: **no agent holds a daemon.** Costs a Compose translator that must be small and strict; that is the point of section 2. |

**The shape.** A stack has an id `stk_<26 base32>` (as a workspace's), a record `<state_dir>/stacks/<id>/stack.json` written only by the Bridge, one **internal** network `cirak-sk-<id>` (labelled for this
Bridge and this stack, as the workspace network is, F4), containers `cirak-sk-<id>-<service>` with a label `cirak.role=stack-service`, and a list of **named volumes** (section 4). Every container has the
floor of 7.3 as far as an image allows it (section 2.3), limits from the definition (section 4.2), and **no network but the stack's**, plus an **egress proxy per service that declares egress**, on the
named sets of A11 (so the configuration service that reads a private repository reaches `github.com` and nothing else). The Bridge never mounts a host path outside `<state_dir>/stacks/<id>/` and the
repository's read-only checkout (section 2.2).

**The definition.** A stack is not "all the Compose files that exist": it is a file `stack.yaml` in the repository of the project that owns the stack (or in the operator's templates directory), naming:
the Compose files **in that repository**, a closed `overrides` map, `entry` (the one service that has a web face), `hosts` (names that must resolve inside, section 2.2), `egress` per service (a set
name), `secrets` (names, section 5) and `modules` (the services an agent may replace, section 3). The maintainer's four files merge into **one stack** by listing them; the shared external network is
replaced by the stack's own. A definition that names a file outside the repository is refused.

## 2. Which Compose is accepted

### 2.1 The rule

Accept a **closed list** of keys and values; refuse the rest **by name, before a single container is made**. `cirak stack check <stack.yaml>` runs the translation **offline** (no daemon, no network, no
image pulled) and prints, per service, what it accepts and what it refuses and why, in the same words the console shows. It is the first thing built (section 8) because it needs nothing of the host and
it tells the maintainer, on his real files, what his stack would need. The Compose semantics below are from memory of the specification, **UNVERIFIED** here: the one page read (the services reference)
documents only part of the keys. **Which decisions rest on that memory** are marked **†** in the table: a refusal does not (a key that is refused by name is refused whatever Compose does with it); an acceptance does, and `cirak stack check` (S2), run on real files, is what turns † into a fact.

### 2.2 The table

| Compose | Decision | Why and what replaces it |
|---|---|---|
| `image` | **accepted**, resolved to a **digest** at prepare time (section 5); a tag alone is never run | one pinned image per service, as a workspace's template |
| `build` | **refused in the first slices** | a build runs arbitrary `RUN` commands with a network; it is a second sandbox. Later: Cirak builds from the repository's Dockerfile with no network except the proxy and a time bound (section 8, S8) |
| `command`, `entrypoint`, `working_dir`, `init`, `stop_signal`, `stop_grace_period` | accepted | bounded in length |
| `environment`, `env_file` | accepted; values may be literal **or** `${secret:NAME}`; an `env_file` only **inside** the repository | a literal that looks like a secret is **warned**, not guessed |
| `secrets` (Compose) † | accepted as names of the console's store (section 5) | the file is written by the Bridge 0400 into a per-service directory mounted read-only at `/run/secrets/<name>` |
| `ports` | **container ports only** become the service's declared ports; a **host** port is refused | the host's ports belong to the console and the gateway; the entry (section 6) is how a person reaches it |
| `expose` | accepted | informational |
| `networks` | accepted only as the stack's one network, with `aliases` | an `external` network is refused: the stack is the network |
| `container_name` | **refused, with a rename** | the name is the Bridge's (`cirak-sk-<id>-<service>`); inside, the **service name** and its `aliases` resolve, which is what clients use |
| `extra_hosts` † | accepted **only** when the address is another service of the stack (becomes an alias); a host IP is refused | the "fixed host IP for the public name" becomes `hosts: {login.example.test: gateway}` (an alias of the entry service inside the network) |
| `volumes` | a **named volume** of the stack (section 4); a **bind** only of a path **inside the repository checkout, read-only** (for example SQL init scripts); `docker.sock`, any other host path and `tmpfs` over 256 MiB refused | `/var/run/docker.sock` is refused with the **gateway answer** below |
| `depends_on` † | accepted with the three conditions (`service_started`, `service_healthy`, `service_completed_successfully`: **UNVERIFIED**, the page read shows only `service_healthy`) | the order of start and the one-shot jobs (migrations, client bootstrap) |
| `healthcheck` † | accepted, bounded interval and timeout | needed for `service_healthy` and for the stack view |
| `restart` † | `no`, `on-failure` (bounded retries) | `always` is refused: a stack is stopped when idle |
| `deploy.resources`, `mem_limit`, `cpus`, `pids_limit` † | accepted as **requests**, clamped by `stack.max_*` | the sum is checked at start (section 4.2) |
| `user` † | numeric, not root **unless the image's own is root** (many database images start as root and drop) | the rootless daemon maps container root to a subordinate id; it is not host root |
| `cap_add` | only `CHOWN`, `DAC_OVERRIDE`, `FOWNER`, `SETGID`, `SETUID`, `NET_BIND_SERVICE`; `cap_drop: ALL` is the default | what entry scripts of database images need, nothing wider |
| `read_only` | default **true** where the image allows; a service may declare `read_only: false` with a named writable volume | |
| `privileged`, `devices`, `security_opt`, `sysctls`, `pid`, `ipc`, `userns_mode`, `cgroup_parent`, `network_mode`, `runtime`, `ulimits` over a bound | **refused** | each is a way out of the floor |
| `platform` | `linux/arm64` accepted; `linux/amd64` on an arm64 host **refused unless emulation is enabled by the operator** (section 5.3) | |
| `profiles`, `extends`, `include`, `x-*` † | `profiles` and `extends`/`include` resolved **inside the repository** with a depth and size bound; `x-*` ignored | |
| `labels` | a label starting with `cirak.` is **refused**; others are stored, not interpreted | a label must not forge the Bridge's `cirak.*` labels |
| `logging`, `deploy.replicas > 1`, `scale` | `logging` driver dropped (the Bridge's own bounded log is used); replicas fixed to 1 | |

**The gateway answer (a mount of `docker.sock`).** A gateway that discovers services through the Docker socket needs *a list of this stack's containers* and nothing else. Three ways, in order of
recommendation:
1. **Generated file configuration:** the Bridge renders the gateway's own file-provider configuration from the stack definition (`entry`, `hosts`, ports, health) and starts the gateway with it. Needs
   a template per gateway product; the first one is whatever the maintainer runs (DQ-S1).
2. **A filtered, read-only view of this stack only:** a small Cirak-owned program (`cirak-stack-docker-view`, static, no shell) in the stack, serving **on a Unix socket mounted at the gateway's
   `/var/run/docker.sock`** exactly `GET /version`, `GET /containers/json` and `GET /containers/{id}/json` **of this stack's labelled containers** (names, labels, networks, addresses; **no `Env`, no
   `Mounts`, no host paths**), and a filtered `GET /events`; it answers every other method and path with 403. The gateway's configuration stays what it is today. Costs a socket-compatible server and
   a review of what a gateway reads (**UNVERIFIED**: which fields each product needs).
3. **Refuse the stack** with the sentence "this service reads the Docker socket; the stack cannot start" until one of the above exists.

### 2.3 What every service gets

Capabilities dropped (plus the six above **if the stack definition asks; only the definition, in the repository or the operator's templates directory, ever asks: never a prompt, a Chat tool or a console field**, and `cirak stack check` prints each one asked), no-new-privileges, pid, memory and CPU limits, a bounded json log, **no network but the stack's**, restart `no`/`on-failure`, a numeric user. Images
that cannot run under this floor (a `chown` of their data directory on every start, a service that needs a capability not listed) fail at start with the **service name and the reason** in one line;
a named profile per such image may be added to the catalog (section 8, S1) after a review, never from a repository's file.

## 3. The module under work takes the place of a service

**The mechanism (recommended): a forwarder per replaced service.** Each service listed in `modules` gets, **in addition**, a tiny Cirak-owned container `cirak-sk-<id>-fwd-<service>` (a static TCP
forwarder, the same family as the egress proxy: no shell, read-only root, no capability) that holds the service's **alias** in the stack network. Its target is a record the Bridge writes
(`<state_dir>/stacks/<id>/fwd/<service>.json`, mounted read-only into the forwarder, re-read on change): either **the ready service's container** (the default) or **a workspace's address and port**.
A **switch** is a rewrite of that record: no container restarts, no alias moved by hand, all connections to the old target are closed, the console and the audit line say who switched what.

Why a forwarder and not "the workspace joins the stack network under the service's alias":
- two modules in **one** workspace (SHARE-WS, #1932: several agents of a project in one container, or split over several) would both want port 8080 on one address; the forwarder remaps
  `alias:8080` to `workspace:3001` and `workspace:3002`;
- no workspace is ever **on** the stack network itself: the test runner direction uses forwarders too (`reach`, 6.3);
- the switch is atomic and visible; a Docker alias is not.

**The workspace's side** (**Option A** of section 3.1, **STACK-DQ-ISO**: written as A because it is the shorter text; B changes only which network the forwarder joins). The agent runs its module in its workspace (a dev server, as D122 allows: a process left behind is found by the next prompt). The workspace must be able to be *reached* by the forwarder, so the workspace container is joined (after its create, as its egress network is, ADR-038 section 6) to a second, narrow network
**`cirak-sk-<id>-mods`** that holds **only the forwarders and the workspaces of the change set, not the services**. A forwarder is on **two** networks: the stack's (where it holds the service's alias,
so the other services call it by the name they always used) and `mods` (where it reaches the workspace). A workspace on `mods` therefore reaches the forwarders and the other workspaces of the change
set, and **not the database or the broker**. A module that must call a service itself (the module under work is a client of the database) gets a forwarder **in the other direction**
(`reach: [db, broker]` in the definition: one forwarder per reached service, on `mods`, holding the service's name there). The honest limit: Docker has no per-port network policy, so everything on
one network can talk to everything else on it; the stack is **one trust domain with the modules under work**, and a stack is for **trusted repositories and prompts only** (the rule D122 and D126
already use).

**Mode `image` (a freshly built image replaces the service) is a later slice** and needs Cirak to build (section 2.2, `build`); until then a module is always "the agent's running copy".

**A change set.** A named record (`giris-yenileme`): `{ name, stack, modules: [{service, project, branch, workspace, directory, port, health, mode}], order, created }`. Rules:
- a module is **one** of: `ready` (the service's own container) or `agent` (a workspace's port): the **switch per module**, so a failure is narrowed by putting one module back;
- `order` is the order in which modules are made ready and checked (a contract changed on both sides: the provider before the consumer); the Bridge starts or restarts nothing by itself in that
  order unless asked: it **checks health** in that order and says the first one that is not healthy;
- **what is tried together** is recorded: a **run record** `<state_dir>/stacks/<id>/runs/<n>.json` has the change set's name, for every module its project, branch and **the commit read in its workspace**
  (asked **through the exec relay as the workspace's own user**, `git rev-parse HEAD`; the Bridge never runs git on a `work/` directory on the host, A1 WP2's rule), for every ready service the **image
  digest**, the time, and the result the agent reports (an exit code and a one-line summary). The console and Chat show "tried together: A@abc1234 + B@def5678 + ready images";
- **two change sets at once:** section 4.3.

### 3.1 What this changes in earlier records, and the two ways (STACK-DQ-ISO)

**This section changes ADR-038 and A5; it is not decided.** ADR-038 7.3 and 7.4 give every workspace **its own internal network**, so **a workspace cannot reach another workspace**, and the Engine
allowlist (`internal/workspace/docker/engine.go`, `allowed`, `connectBodyOK`) lets the Bridge connect **one** thing to a network: the workspace's **own egress proxy**,
`POST /networks/cirak-eg-<id>/connect` with exactly `{"Container":"cirak-px-<id>"}`. The mechanism above (**Option A**) puts the workspaces of a change set on one **`mods`** network, so it breaks both.
Two ways, to be chosen by the maintainer:

| | **Option A: the workspaces join `mods`** (the mechanism of section 3 as written) | **Option B: the forwarder joins the workspace's own network** |
|---|---|---|
| Who reaches whom | every workspace of the change set reaches **every other workspace** of it on **every port**, and the forwarders | a workspace reaches **only the forwarders** that were joined to its network, on the forwarded ports; **workspaces still cannot reach each other** |
| Exception to ADR-038's isolation | **yes**: "workspaces cannot reach each other" is false inside a change set | **none for workspaces**; a Cirak-owned forwarder (no shell, read-only root, no capability) is a second occupant of the workspace's network, beside its proxy |
| Allowlist change | new route `POST /networks/cirak-sk-<sid>-mods/connect` with the body **exactly** `{"Container":"cirak-ws-<wid>"}` (or `{"Container":"cirak-sk-<sid>-fwd-<name>"}`), one key, **no `EndpointConfig`, no `Aliases`, no `IPAMConfig`** (a workspace cannot take a service's alias; the forwarders get their aliases at create time); a function `connectModsBodyOK` beside `connectBodyOK`, which stays as it is; and `POST /networks/cirak-sk-<sid>-mods/disconnect` with exactly `{"Container":"cirak-ws-<wid>"}` and no `Force`; `<sid>` is `stk_` and 26 base32 characters | new route `POST /networks/cirak-ws-<wid>/connect` with the body **exactly** `{"Container":"cirak-sk-<sid>-fwd-<name>","EndpointConfig":{"Aliases":["<service>"]}}` (the one place an alias is allowed: a Cirak-owned forwarder, the service's own name, a checked name) and its `disconnect` of the same container; **no** route that joins a workspace to anything |
| What the Bridge checks before it calls (not part of the allowlist, which is syntactic) | `<wid>` is named in the change set of that stack, the owner is the same, the network carries this Bridge's labels | the forwarder is of a stack whose change set names that workspace |
| Cost | one `mods` network per change set, one forwarder per replaced service | one forwarder **per service and per workspace** (a static binary: a few MiB each), and more allowlist lines |

**What the exception costs under A (the row in section 7):** a workspace of the change set (prompt-injected, or running a hostile dependency) reaches the **dev server, the debug port and the code-server
port of the others** (code-server and OpenCode are behind a password, which it may try), and a request sent **through** another workspace's service uses **that** workspace's egress list, which may be
wider than its own. The stack is already "one trust domain with the modules under work" (section 3), so A adds the workspaces **to each other**, not to the services; it is limited to the
workspaces the person put in **one change set**, of one owner, **trusted repositories and prompts only**.

**The end-to-end switch (6.3) no longer joins a workspace to the stack network.** It used a second exception (the whole stack, the database and the broker, reachable from a workspace). Changed here: a test
runner reaches **only the services listed in `reach`** (typically the entry), through the same kind of forwarder (on `mods` under A, on the workspace's own network under B), so no workspace is ever
connected to the stack network `cirak-sk-<id>` itself, and the allowlist has no route for it.

**Recommendation (STACK-DQ-ISO, section 10): Option B**, because it keeps the rule of ADR-038 that workspaces cannot reach each other and costs only more small containers; **A if the maintainer wants
fewer containers and accepts that workspaces of one change set see each other.** Nothing here is built; S5 (forwarders, one module) waits for the answer, because the first allowlist line depends on it.

## 4. One stack for all, or one per group

### 4.1 Data

A stack's state is its **named volumes** (the daemon's own, labelled for the stack; removed by the Engine call, **not** by a host path, so the A12 problem of a directory the Bridge's uid cannot empty
does not appear), plus `<state_dir>/stacks/<id>/` (record, forwarder records, run records, secrets files). A volume is created empty or from a **seed**:
- a **seed** is a repository's own files (SQL init scripts bind-mounted read-only, the usual `docker-entrypoint-initdb.d`), run by the image on its first start. This is the recommended way: it is plain,
  versioned and needs nothing of Cirak;
- a **baseline** is a **cold copy** of a stopped stack's volumes taken by the operator ("save as baseline") by a helper container that mounts the volume read-only and writes a tar to a second
  volume; "reset to baseline" restores it. A database is copied **only when stopped** (a running copy is not consistent: stated). Built later (S6).

### 4.2 Memory and limits

The definition's requests are **summed** and compared with `stack.max_memory_mib` and the host's free memory at start; over it, the start is refused with the numbers (`stack_memory`). The same shape
as the workspace disk watermark (ADR-038 7.6). **The host's memory is not known to the planner or to this record** (DQ-S3).

### 4.3 How many

Recommendation: **one stack running at a time on the host by default** (`stack.max_running: 1`), a second only if the sum of both fits `stack.max_memory_mib`. A start that finds the stack **taken**
is refused with `stack_taken`: the console and the answer say **whose change set holds it, since when, and how long it has been idle**, and give the operator a "stop it" and a "queue me" (the second
start happens when the first stops, or idle-stops, 30 minutes by default, section 6.3). **Data collisions** do not exist across change sets because each stack has **its own volumes**; two change sets
of the **same** stack definition are two stacks (two ids), each prepared once (images are shared by the daemon).
**Who may restart it:** the **operator** in the console always; **Chat** only through bounded tools (`stack_status`, `stack_start`, `stack_stop`, an hourly cap, only for stacks named in the project's
template, **no** edit of the definition and **no** secret). A person who is not the operator never sees a value.

## 5. Secrets, private images, other architectures

### 5.1 Secrets

Compose names a secret (`${secret:CONFIG_REPO_TOKEN}` or a `secrets:` entry); the **value** is kept by the console's store (the place ADR-038 A4 keeps accounts' tokens; a **generic named secret** is a
new use of it and is built in S3: **UNVERIFIED** that the store as it is can hold arbitrary names) and is written by the Bridge into the per-service directory 0400, owned by the service's user,
mounted at `/run/secrets/<name>`; for an image that only reads environment variables the Bridge puts the value in the **create body's `Env`**, which the daemon user and `docker inspect` can read (the
same trust as the workspace's own create body today, and **stated**). A value is **never** in Chat, in the answer of a tool, in the audit line (the name is), in the run record or in `stack.json`, and **the audit line and the run record never print a create body** (an `Env` included): they carry names, digests and counts. The
stack view redacts **known values** from logs by exact match, a **best effort** (a derived value, such as a base64 of the secret, is not caught: stated).

### 5.2 Private images and the pull

**A rule of an earlier record changes here** (question DQ-S6): ADR-038 says the image is inspected and **never pulled**. A stack needs images that nobody built by hand on the host. Recommendation: a
separate operator step **`cirak stack prepare <id>`** (console button the same): the **Bridge** (not an agent, not a workspace) pulls each image **with the registry credential of its host** (a secret
of the store named by the registry host), through the daemon, **bounded** (size, time, a count) and **records the digest**; a tag in Compose becomes the digest the pull returned, shown to the
operator to confirm. **A start never pulls**; an image not prepared is `stack_image` as a workspace's missing image is. The pull uses the host's network, not a workspace's, and is audited
(image name and digest, never the credential).

### 5.3 The wrong architecture, said before the start

`prepare` asks the registry for the platforms of each image (the daemon's `GET /distribution/{name}/json`, and `GET /info` for its own architecture: **UNVERIFIED**, the API page read did not
reach those paths) and compares. A service whose image has **no arm64** build is reported **at `check` and at `prepare`**, in one sentence naming it, **never at start**. What then:
- **default: the stack does not start** and the sentence says what to do (an arm64 image, a build, or emulation);
- **emulation** (QEMU through `binfmt_misc`) is an **operator's host change**, not Cirak's: the page read says the one-time install of the emulators is a **privileged** container run
  (`tonistiigi/binfmt --install all`) with a kernel of 4.8 or later, and that emulation "can be much slower"; it may fail for JIT-heavy services (**UNVERIFIED**, from memory: Java is the usual
  trouble). When the operator has done it, a service may say `platform: linux/amd64` and the definition marks it `emulated`, shown in the console. Cirak never installs emulators.

## 6. Seeing it

### 6.1 The entry

The stack's `entry` service has a web face at `stk--<label>.<ws domain>` (the host scheme of A5, section 1: one DNS level under the workspace domain; `<label>` the stack id after `stk_`), through the
**same** way in: Traefik wildcard router, the gate's login ticket and `__Host-` cookie, **one Bridge forwarder socket** to the stack's entry, **no** identity header on the stack host. Other services
marked `web: true` in the definition get `<service>--<label>`. A service that is not marked is **not** reachable from the browser. **No clash with A5's names** (`<port>--<label>`, `code--<label>`, `pub--<token>`): the stack's label is the 26 characters after `stk_`, a workspace's the 26 after `ws_`, both random, and the Bridge keeps **one table of hosts**; a stack host that is already in it is refused at start, the prefix `stk--` is reserved, and a service marked `web: true` whose name is `code`, `pub`, `stk` or only digits is refused by `cirak stack check`. **Public** exposure of a stack is out of scope (A5's public port
rules do not apply; none is proposed).
**Names that must be the same inside and outside** (an OAuth2 issuer, a login redirect): the definition's `hosts` makes the public name resolve **inside** the network to the entry service. Whether a
service of the maintainer's needs **https** between services for that name (a private CA) is a question (DQ-S4); until answered the record assumes http inside.

### 6.2 Health and logs the agents can read

A Cirak-owned **stack view** container (`cirak-sk-<id>-view`, static, read-only root) on the **modules** network, fed by the Bridge through a read-only bind of `<state_dir>/stacks/<id>/view/`,
serves **`GET /status`** (each service: state, health, restarts, image digest) and **`GET /logs/<service>?lines=N`** (a bounded ring, 1 MiB per service, redacted as in 5.1). An agent in a joined
workspace uses `curl`. **No mount is added to a running workspace** (Docker cannot) and **no new tool is needed**; Chat gets the same through `stack_status`.

### 6.3 End-to-end tests, and idle

A test runner (a browser driver, an HTTP suite) runs **in the agent's workspace**, as every other command (A8). For it to reach services it needs **forwarders in the other direction** (`reach`, section 3), **never the stack network itself** (section 3.1: no workspace is connected to `cirak-sk-<id>`); the record's
default is that the **test runner direction is a separate switch** per change set (`e2e: true`) that adds the entry service (and what the definition lists) to `reach`, on the same trust basis as above, and the
run record notes that it did. A stack is **stopped when idle**: no joined workspace running, no connection through the entry for `stack.idle_stop_minutes` (default 30); a stop keeps the volumes and
the records, and the console says "stopped, idle".

## 7. Threats

| Threat | What stops it | Pinned by (to build) |
|---|---|---|
| a workspace holding a daemon | no socket, no DinD; the Bridge is the only caller of the Engine | a test that no workspace body carries a socket mount |
| a Compose file that asks for a host path, a socket, privileged, host ports | the closed list; refusal before start | the check's golden outputs |
| a container of the stack that reaches a workspace or the host | internal network only; egress only through a per-service proxy on named sets | a body test per service |
| a forged `cirak.*` label or a name collision with a workspace | the Bridge's own labels set after the file's; names are the Bridge's; an existing container of a stack name that is not ours is refused (as F4) | a test as the cleaner's `workspace_ownership` |
| the gateway's view of the daemon | the filtered view, or no view | the view's allowlist test |
| a secret in Chat, logs or the run record | names only; redaction by exact match; the Env case stated | a test per sink |
| an image pulled by a start | start never pulls; prepare pins by digest | a daemon-fake that fails any pull at start |
| a stack that eats the host | `max_running`, the memory sum, the disk watermark counting the stack's volumes, idle stop | the refusal tests |
| a hostile repository's Compose | trusted repositories only; the offline check reads files inside the repository only, bounded | the check's size and depth bounds |
| a workspace reaches another workspace of the change set (**STACK-DQ-ISO**, section 3.1) | **Option B: cannot**: a workspace sees only the forwarders joined to its own network. **Option A: stated exception**, limited to the workspaces of one change set of one owner, an `--internal` network, no route that joins a workspace to the stack network, a body with no alias; trusted repositories and prompts only | golden bodies for `connectModsBodyOK` (or the workspace-network route): only the one exact body passes; a test that **no** allowed call joins a workspace container to `cirak-sk-<id>` |
| the module under work attacks the services | **not stopped** (one trust domain, section 3); trusted repositories and prompts only | stated in the console's confirmation |

## 8. Slices and the order

| Slice | What | Needs a daemon? | Why this order |
|---|---|---|---|
| **S1** | **Helper services beside one workspace** (the smallest useful): a **closed catalog** in the templates file: `postgres`, `redis`, `rabbitmq`, each an image **by digest**, a healthcheck, a named volume, the capabilities it needs (a reviewed profile), an alias on **the workspace's own internal network**. A template's `services: ["postgres"]` starts it with the workspace and stops it with it; the console shows its state and a "reset data". No Compose parsing | yes (fake in tests) | uses what exists (A5/A10/A12 patterns), no new trust domain beyond one workspace; the agent's build and tests get a real database now |
| **S2** | `cirak stack check`: the **offline** Compose-subset translator and its refusals on the maintainer's real files | no | tells the maintainer what his stack would need; **no host contact** |
| **S3** | the stack record, `prepare` (pull, digests, platform report), the console's secret names, start/stop of **services without a module**, the stack network and volumes | yes | the stack runs as it is: the "try the ready whole" case |
| **S4** | the entry host (`stk--`), the stack view, idle stop, `max_running`/memory sum | yes | seeing it |
| **S5** | forwarders, **one module**, the `modules` network, the run record | yes | the point of the whole |
| **S6** | the **change set** of several modules, switch per module, order check, two change sets (`stack_taken`, queue), baseline copy | yes | what the maintainer said he does |
| **S7** | Chat tools (`stack_status`, `stack_start`, `stack_stop`), the gateway's filtered docker view (2.2) | yes | after the console path is trusted |
| **S8** | Cirak builds an image from a repository's Dockerfile; emulation as an operator-enabled service | yes | the least safe parts last |

Each slice has its own review before the next (the slices of ADR-038 are the model). S1 and S2 can start in parallel.

## 9. Not decided here, not built

The Kubernetes provider (ADR-038 section 7) and several hosts (MACHINES, #1937) are not touched: a stack is one host's. SHARE-WS (#1932) decides whether several agents of a project share a
container; this record only needs "a module is a (workspace, directory, port)" from it. The service **discovery by labels** of products other than the gateway is not studied. Sizes, startup times and
the memory of the maintainer's twelve containers are **unknown**.

## 10. DESIGN-QUESTIONs (for the maintainer, in plain words)

- **DQ-S1. Which gateway do you use?** Its name and how it finds services. Preferred answer for us: it can read **a file** we write for it. If it can only read the Docker socket, we offer **a list of this
  stack's containers only, read-only** (section 2.2). Recommendation: the file, then the filtered list.
- **DQ-S2. Images for amd64 only on an arm64 server.** Which services? Cirak will tell you before a start. Do you want us to **refuse until there is an arm64 image**, or will you set up **emulation on
  the server** yourself (slower, may fail for some services)? Recommendation: refuse by default, emulation only by your decision per service.
- **DQ-S3. How much memory has the server for a stack?** A dozen JVM-type containers are usually several GB. May a **second change set wait** while the first is running (we say who holds it and offer
  to stop it)? Recommendation: one stack at a time, a second waits.
- **DQ-S4. The public name of your login page and OAuth2 server:** must services talk to each other by that name over **https**? (We can make the name resolve inside the stack; https between services
  needs a private certificate.) Recommendation: http inside the stack, https only at the entry, if your OAuth2 server allows it.
- **DQ-S5. Private images and the configuration service's token:** from which registry, and is **one read-only token** acceptable? Recommendation: one token per registry host, stored by name in the console.
- **STACK-DQ-ISO (for the maintainer, it changes an earlier record: ADR-038 7.3/7.4 "workspaces cannot reach each other", and the Engine allowlist of `connectBodyOK`).** Several of your agents'
  workspaces take part in one change set. **May they see each other** (Option A, fewer containers), **or must each stay alone and only a small Cirak program of ours reach it** (Option B, more containers,
  the rule stays)? Section 3.1 has the exact calls and bodies of both. Recommendation: **B**. Until you answer, no slice that joins anything to a workspace's network (S5, S6) is built.
- **DQ-S6 (for the planner, a rule of an earlier record).** ADR-038 **section 6, "Create"** ("the image is inspected and never pulled") says the Bridge **never pulls** an image; the rule changed is that one; a stack needs `prepare` (section 5.2) to pull, by the operator's command, digest-pinned,
  bounded, audited. **Question: may the Bridge pull for a stack under those limits?** Recommendation: yes.
- **DQ-S7 (for the planner).** It changes no rule of an earlier record, it is a rule of this one (2.3 and S1). The helper catalog (S1) is **reviewed code**, one profile per image (section 2.3). **May an operator add an entry to the catalog by a file** (a digest and the six
  capabilities at most), or only by a Cirak release? Recommendation: by a release, until S3.

## 11. What was read

Pages (read through a fetch agent; summaries): Docker rootless mode (`docs.docker.com/engine/security/rootless/`): needs `newuidmap` and `newgidmap` (`uidmap` package), at least 65 536 subordinate ids,
"does not use SETUID binaries or file capabilities, except `newuidmap` and `newgidmap`"; it says **nothing** of running rootless Docker inside a container. Multi-platform builds
(`docs.docker.com/build/building/multi-platform/`): QEMU emulation through `binfmt_misc`; a manual install is `docker run --privileged --rm tonistiigi/binfmt --install all`, kernel 4.8 or later;
emulation "can be much slower". Sysbox (`github.com/nestybox/sysbox`, install and compatibility pages): the installer adds a `sysbox-runc` runtime to `/etc/docker/daemon.json`, needs systemd and a
native (not snap) Docker; **no mention of rootless Docker** (UNVERIFIED either way). Compose services reference: only part of the keys documented on the page fetched (UNVERIFIED for the rest). Engine
API v1.44: the page is a stub that links to a large specification; the endpoints for platforms and the architecture were **not** confirmed. Cirak: ADR-038 sections 3, 6, 7.3, 7.4, 7.6 and 9, A5
sections 0 and 1, A8, A10, A11, A12 (PR #1918), `internal/workspace/docker/engine.go` (the allowlist).
