# ADR-038 Amendment A1: where Cirak runs, templates and the toolchain (D83, D84)

> **Amended by [ADR-038 A2](ADR-038-A2-container-primary-and-harness-profiles.md) (D89, D90, 2026-12-20):** container mode becomes the primary deployment target, superseding section 1.1's "the host binary is the default" and the order of the summary table once the section 1.2 preconditions (unchanged) are met; harness profiles; the terminal-free rule. The text below is as written on 2026-12-18.

Date: 2026-12-18. Status: **ACCEPTED** by **D83** (where Cirak itself runs; Agent Substrate not planned) and **D84** (toolchain from the repository, our own registry, presets), both of
the maintainer, 2026-12-18, issue #117 (D84 item 4 was corrected by the maintainer the same day; this record follows the corrected text). This amendment amends ADR-038 sections 3, 5, 8
and 11 and adds slices (section 7). It writes no code and changes no default: the host binary stays the default, host mode stays the only mode until the W slices of ADR-038 are merged,
and the Kubernetes proven-need threshold (ADR-038 9.2) is unchanged. It changes no D-item. Task #1290.

**Evidence base.** Facts about Cirak cite `main` `4619966` (2026-12-18). Facts about Kubernetes Agent Sandbox and GKE Agent Substrate are static reading of the official pages on 2026-12-18
through a read-only fetch (a subagent whose output was treated as data), listed in section 8 with each URL; nothing was run against a Docker daemon, a cluster, a registry, a live Bridge or a
harness. A fact not settled by a source is marked **UNVERIFIED**, and every UNVERIFIED item that a slice depends on has a "does not ship" outcome in that slice (section 7). **No registry
product is chosen or named here** (maintainer, D84 item 4): the design says only "our own registry".

## 0. Summary

| # | Topic | Decision (source) |
|---|---|---|
| 1 | Host | The host binary stays the default on a single machine, on macOS and on Windows (D83 1). |
| 2 | Docker | **Cirak as a container** (compose or a Swarm stack), given **only the rootless `cirak-ws` socket**, is a second option **after the migration of ADR-038 section 11** (D83 2); preconditions in 1.2. |
| 3 | Kubernetes | **Cirak runs in the cluster** (Deployment, 1 replica, PVC, ServiceAccount, a namespaced Role on `cirak-workspaces`), replacing "the Bridge stays on the host" of ADR-038 section 8; workspaces are **Agent Sandbox** objects, the **workspace agent dials back** to the Cirak Service; the 9.2 threshold is unchanged: designed, not built (D83 3). |
| 4 | Agent Substrate | **Not planned** (D83 4), with three reasons and two ideas kept (1.5). |
| 5 | Templates | **Versioned plain files**, no Terraform; a field list; a workspace keeps its template version; an update that removes a chosen option asks again (D84 1; section 2). |
| 6 | Toolchain | `devcontainer.json` first, then detection, then a polyglot image, **built outside the workspace on the rootless daemon**, never Docker inside a workspace; the `untrusted` template ignores repository build files (D84 2, 3; section 3). |
| 7 | Registries | Global registries as before; **our own registry is an additional trusted source**, not a gate every image passes (D84 4; 3.5). |
| 8 | Presets | go, node, java, rust, **python**, polyglot, more by template (D84 5; 3.4). |
| 9 | Cirak's own parts | From a **read-only volume** (code-server, the workspace agent, the pinned Claude CLI), so any devcontainer image works; VS Code through code-server inside each workspace behind the console gate (D84 6; section 4). |
| 10 | Transcript source | The same JSONL view in every mode; only the source differs (D83 5; section 5). The view itself is ADR-041, a separate task. |
| 11 | Open | Four DESIGN-QUESTIONs (section 6), the first about the single-writer scan inside a workspace. |

## 1. Where Cirak runs (D83)

### 1.1 The host binary is the default

Nothing changes for a host install, a macOS or a Windows machine, or any deployment with one host: `cirak` runs as the service user, `workspace.provider` stays `host`, and every ADR-038
slice that ships keeps that default. The two options below are **additional** deployments of the same binary; neither is the recommended path for a single machine.

### 1.2 Docker: Cirak as a container (second option, after the migration)

Cirak runs as a container, from a compose file or a Swarm stack, and manages workspaces through the **rootless `cirak-ws` daemon only**: the container is given that daemon's socket and nothing
else of Docker. **The rootful socket is never mounted** (ADR-038 Q1, D67; a Cirak that held the rootful socket would hold a root-equivalent credential).

**Preconditions (all of them; the first is the end of ADR-038 section 11):**
1. **The migration is complete:** slices W0 to W7 of ADR-038 are merged and green, slice H1 is in place, the workspace agent exists (it is built for Docker mode first, ADR-038 9.2), and
   **no write-capable host-mode harness is left** (the host OpenCode server and the host-mode Claude workers have moved). Until then the Cirak container would sit beside host harnesses that share
   its reach (ADR-038 10.4) and the claim "isolated from each other" cannot be made (ADR-038 11 item 8).
2. **The transcript source works without a host path** (section 5): the Cirak container does not see the host directories that today's host-mode Bridge reads.
3. **State is on named volumes or bind mounts the operator owns** (`workspace.state_dir`, the overlay, `deleted.json`, `workspaces.json`, the audit journal, the artifact store), backed up as
   ADR-036 and ADR-038 6.4 already require.
4. **The socket reaches the container without widening it:** the rootless socket is owned by `cirak-ws`; how a container user is allowed to use it (group, a mapped uid, a proxy) is **UNVERIFIED**
   and is settled by slice CC1 (section 7). **Outcome:** if CC1 cannot show a mount that gives the container the rootless socket and no other daemon access, the Cirak container **does not ship**.

What does not change: the workspaces stay plain containers on the rootless daemon with the flags of ADR-038 7.3, and the host-side parts of ADR-038 row 3 of the decision summary (the
console gate, oauth2-proxy, the audit journal, the overlay, the artifact store) keep their roles; as containers the Bridge and the gate (a second process of the same binary) may be two
containers sharing the state volumes.

### 1.3 Kubernetes: Cirak in the cluster (designed, not built)

This replaces ADR-038 section 8's sentence "The Bridge stays on the host". Nothing here is built before **ADR-038 9.2 is met** (one demand trigger, all preconditions, a D-item): it exists so that
the interface does not paint the design into a corner.

- **Cirak itself.** A **Deployment with 1 replica** (strategy `Recreate`: the writer locks of ADR-010 and a ReadWriteOnce volume do not allow two Bridges), its state on a **PVC**
  (`workspace.state_dir` and the stores above), a **ServiceAccount**, and a **Service** that the workspace agents dial. Cirak lives in its own namespace (here `cirak`); the workspaces live in
  `cirak-workspaces` (ADR-038 8: ResourceQuota K7, Pod Security **restricted** K4, default-deny NetworkPolicy K1).
- **Workspaces are Agent Sandbox objects** (kubernetes-sigs, SIG Apps), not bare pods:
  - `Sandbox` is "a declarative API for managing a single, stateful pod with a stable identity and persistent storage" (AS2); the extension kinds are `SandboxTemplate` (reusable templates),
    `SandboxClaim` (create Sandboxes, from a `SandboxWarmPool`) and `SandboxWarmPool` (a pool of pre-warmed Sandboxes) (AS1, AS3 to AS5).
  - **Isolation** is the pod's `runtimeClassName`: the docs state that gVisor is supported "through the standard Kubernetes `runtimeClassName` field" (AS9) and that Kata is a second option (AS12).
    The template pins a **gVisor RuntimeClass**; a cluster without it refuses to start workspaces (as ADR-038 8 refuses without NetworkPolicy).
  - **Persistence and pause:** `volumeClaimTemplates` create PVCs that are "kept while the Sandbox is suspended or retained after expiry" (AS18); `operatingMode: Suspended` "terminates the
    backing Pod but retains the Sandbox object and its volumes", and resuming "creates a new Pod from the current podTemplate that reattaches the retained volumes" (AS20); `whenDeleted`
    defaults to `Delete` and `Retain` keeps the PVC (AS19); `shutdownTime` and `shutdownPolicy` bound a Sandbox's life (AS22).
  - **Mapping of the ADR-038 states (6.1)**, to be confirmed by slice KS1: running = `Running`; **stopped** = `Suspended`; **dormant** = `Suspended` after the export of ADR-038 6.3 with the sessions
    overlay-archived; **deleted** = the Sandbox deleted with `whenDeleted: Delete` **only after a verified export receipt** (ADR-038 W6), otherwise `Retain`. The lifecycle and snapshot pages of the
    docs were **not read** (AS25): whether a Suspended Sandbox resumes within the health-check window of ADR-038 W5 is **UNVERIFIED**.
  - **Service account token:** a Sandbox created from a template defaults `AutomountServiceAccountToken` to false (AS29), which is ADR-038 8's K5; the template sets it explicitly anyway.
  - **Maturity:** the API reference lists `v1beta1` (AS6) and requires Kubernetes 1.25 or later, 1.29 recommended (AS31, AS32); the pages carry **no explicit stability statement** (AS8). A
    `v1alpha1` to `v1beta1` migration guide exists (not read). The CRD versions are therefore pinned in the manifests and re-read when K-slices are built.
- **How the Bridge and the workspaces talk.** ADR-038 8 had the Bridge outside the cluster reaching an agent in each pod through one Service. With Cirak in the cluster the direction flips: the
  **workspace agent dials back to the Cirak Service** over one authenticated, TLS-pinned connection (the Coder idea X5, no code), and the Cirak Service is the **only egress** a workspace pod has besides
  the egress proxy. Consequences, stated rather than hidden: (a) the agent endpoint is reachable from every workspace pod, so the connection is bound to **one workspace id by a per-workspace credential**
  (a Secret created with the Sandbox, mounted as a file, never in the pod spec's environment; **UNVERIFIED** how a per-workspace Secret is mounted into a pod that comes from a **shared**
  `SandboxTemplate`, see the KS1 outcome) and an agent can neither name nor reach another workspace's id; (b) a compromised workspace can
  attempt the endpoint, so rate limits and the audit line of every refused handshake are part of KS1; (c) the Service has no external exposure; the console gate stays the only way in from outside.
- **RBAC for the in-cluster ServiceAccount.** A namespaced **Role** on `cirak-workspaces` (never a ClusterRole), bound to the Cirak ServiceAccount of namespace `cirak` by a RoleBinding in
  `cirak-workspaces`:
  - `create`, `get`, `list`, `watch`, `delete` on `sandboxclaims` (API group `extensions.agents.x-k8s.io`), `get`, `list`, `watch` on `sandboxes` (group `agents.x-k8s.io`), `get`, `list`, `watch`
    on `sandboxtemplates` and `sandboxwarmpools`; `get`, `list`, `watch` on `persistentvolumeclaims` and `pods`, `get` on `pods/log`; and `create` and `delete` on `secrets` **in the namespace**: Kubernetes RBAC **cannot** narrow this to the per-workspace Secret (next bullet);
  - **The Secret line is namespace-wide, and says so.** The RBAC reference states that "You cannot restrict **deletecollection** or top-level **create** requests by resource name. For **create**,
    this limitation is because the name of the new object may not be known at authorization time" (https://kubernetes.io/docs/reference/access-authn-authz/rbac/#referring-to-resources; read
    through a fetch whose body came back as a summary, so the quote is that summary's, to be re-checked against the page). `create` on `secrets` therefore cannot carry `resourceNames`; and a
    `delete` limited by `resourceNames` needs the names in advance, which per-workspace Secrets (names derived from the workspace id) do not have. So the Role can create and delete **any**
    Secret of `cirak-workspaces`. The mitigation is not the Role: it is that the namespace holds **only** workspace objects (no other Secret lives there), the admission policy below (a pod may
    mount only a Secret named for its workspace) and, as a requirement of slice KS1, an audit line for each Secret Cirak creates or deletes. **ADR-038 section 8 carries the same wording ("nothing on `secrets` beyond `create` and
    `delete` of the per-workspace password secret") and is read in the same way; this record corrects the reading, and ADR-038 section 8 carries a pointer to it.** The "improvement" below concerns the **pod spec** only, not Secrets.
  - **no** `pods/exec`, no `roles` or `rolebindings`, no `nodes`, no `create` on `sandboxes` or `sandboxtemplates` (the pod spec comes from templates the **operator** applies, not from Cirak). That
    last line is the improvement over ADR-038 8: whether a `SandboxClaim` can name a template **without** a warm pool is **UNVERIFIED** (the API page was truncated; AS4 says a claim creates Sandboxes
    "from a `SandboxWarmPool`"). **Outcome:** if it cannot, Cirak needs `create` on `sandboxes` and the Role is **namespace-admin-equivalent**, exactly as ADR-038 8 says of its pod Role.
  - **Honesty, as ADR-038 8 requires.** Even the narrow Role reaches a pod: a claim causes the Agent Sandbox **controller** to create a pod, and the controller is a cluster component with its own,
    wider RBAC that Cirak's Role does not bound; the operator who installs it trusts it as much as the kube-controller-manager's pod creation. The good-practices point of ADR-038 8 (K3, workload
    creation grants access to the namespace's Secrets) still holds for whoever can write Sandbox objects: that must be only the operator and the controller. Mitigations, which bound it and do not
    remove it: the namespace holds only workspace objects; the restricted profile (K4) and the quota (K7); an admission policy that refuses a pod mounting a Secret not named for that workspace.
- **Packaging.** Plain kustomize manifests in `deploy/kubernetes/` (namespaces, quota, policies, the Role, the Deployment, the Service, the Agent Sandbox template and RuntimeClass reference). No Helm
  chart until a second consumer exists (ADR-038 8).
- **The threshold is unchanged.** ADR-038 9.2 stands word for word: Kubernetes code may be written only when at least one demand trigger and all preconditions hold and the maintainer records it as a
  D-item. This section **designs** the in-cluster form; it does not schedule it.

### 1.4 What each mode keeps on the host

| Mode | Where Cirak runs | Workspaces | Transcript source |
|---|---|---|---|
| host (default) | the service user on the host | none (harnesses on the host) | the file on the host |
| docker (host Bridge) | the service user on the host | containers on the rootless daemon | the bind-mounted `claude/` directory (a file, ADR-038 4.3) **(pending DESIGN-QUESTION 2: D83 item 5 says streamed by the workspace agent)** |
| docker (Cirak as a container) | a container | containers on the rootless daemon | streamed by the workspace agent |
| kubernetes | a Deployment in the cluster | Agent Sandbox objects | streamed by the workspace agent |

### 1.5 Agent Substrate: not planned (D83 item 4)

GKE's Agent Substrate is **not planned** for Cirak. Reading the GKE page (GS1 to GS7): it is an open source system deployed onto **GKE Standard clusters whose control plane and node pools run
version 1.37 or later; Autopilot and earlier versions are not supported** (GS2); its unit is the **Actor**, "a single running instance of an agent", which runs inside shared Workers and "doesn't have
its own Pods or IP addresses" (GS3); an agent is suspended with a snapshot of "active memory (RAM) and local files" and restored "onto an available sandbox in under a second" (GS4, GS5); it is
"designed to run agents at any scale, from tens to millions of concurrent agents", for agents that "spend most of their time waiting for user input" (GS6). The release notes call it generally available
for GKE Standard 1.37+ (GS7; that line came from a summarised part of a very long page, so its wording is a summary).

**The three reasons:**
1. **A platform dependency Cirak should not take.** It is specific to GKE Standard 1.37+; Cirak's cluster form has to run on any conformant cluster (the Agent Sandbox CRDs above are an
   open project that the docs say integrates with "RBAC, namespaces, network policies, and resource quotas", AS26).
2. **Actors are not pods.** The page says that "features that target Pods, such as Kubernetes Services and Agent Gateway, can't target individual Actors" (GS3). ADR-038's isolation is built from
   exactly those per-pod objects (a ServiceAccount, a default-deny NetworkPolicy, a Service for the agent, a PVC per workspace, K4/K5/K7). Adopting Actors would replace the threat model of ADR-038
   10, not extend it.
3. **The design target is many agents, not a few long working environments.** A Cirak workspace is a checked-out repository with processes, a language toolchain and a human who may attach; its
   count is tens at most. A system for up to millions of mostly-waiting agents solves a scale problem Cirak does not have. And "suspending an Actor doesn't preserve its open network connections"
   (GS5): the harness servers and the workspace agent's connection would not survive a suspend.

**Two ideas are kept** (as ideas, no code, and each only inside the mechanisms above):
- **Fast resume of a dormant workspace from a snapshot:** where a platform offers it, a dormant workspace resumes quickly. Agent Sandbox's `Suspended` mode already resumes from retained volumes
  (AS20); a RAM snapshot is not assumed.
- **Credentials injected at the egress proxy so no secret enters a workspace:** the egress proxy of ADR-038 7.4 would add the token to the request, so a workspace holds none. This is a design
  direction for a later slice (section 7, EP1), not a decision, and it would change ADR-038 10.4 only by narrowing it.

## 2. Templates (D84 item 1)

ADR-038 section 5's strict JSON file stays the container of templates; this amendment extends the template object. **Templates are versioned plain files**: no Terraform, no module system, no code
copied from Coder or Dev Containers (ideas only). The file is `workspace.templates_file` (same strict-file rules: at most 1 MiB, no unknown or duplicate key, absolute clean paths, the process
user's, mode 0600).

**Format.** `formatVersion` **2** is the extended object below; **version 1 files load unchanged** (the new fields are absent, which means today's meaning), so the W1 loader and its operators
are not broken. The load refuses an unknown key, a duplicate, a tag-only image and any value outside the bounds in the slice that builds it (TW1, section 7).

**Field list** (what a template can say; each field is either already in ADR-038 section 5 or new):

| Field | Meaning |
|---|---|
| `provider` | which provider the template is for: `docker` (and `kubernetes`, designed); a root with a template of another provider than `workspace.provider` is refused at load |
| `description_for_chat` | one short sentence shown to the Chat client in `list_catalog` so it can choose a template; bounded, redacted, never a path or a secret |
| `hidden_from_chat` | when true the template is **not** listed to Chat and Chat cannot name it in `create_session` (the `untrusted` template defaults to true) |
| `toolchain` | the rule of section 3: `{ "source": "devcontainer" | "detect" | "preset" | "image", "preset": "go|node|java|rust|python|polyglot" }` (for `image`, the digest-pinned `image` of section 5) |
| `registries` | the registries the build and the workspace may pull from (3.5): `{ "global": true, "own": ["<host>/<repo>"] }`; a registry not listed is not reachable by the build |
| `apps` | the tools Cirak puts in the workspace (section 4): `code_server`, `agent`, `claude_cli`, each from the read-only volume at a pinned digest |
| `limits` | `cpus`, `memory_mib`, `pids`, `disk_gib` (ADR-038 section 5 bounds, no defaults) |
| `egress` | the egress allowlist (ADR-035 Q8's default; 7.4); the `untrusted` template's list is tight and has no package registries by default |
| `lifecycle` | `idle_stop_minutes`, `dormant_after_days`, `delete_after_days` (ADR-038 6.6; delete off by default, D67 Q2) and the hooks of 3.3 |
| `ready_pool` | `{ "size": N }`: pre-created idle workspaces for fast start (Docker: created stopped; Kubernetes: a `SandboxWarmPool`, AS5); 0 or absent: none |
| `questions` | what Chat or the operator is asked when a workspace is created from this template (for example the preset, a branch, a size), each with a closed list of answers and a default |

**Versions.** Every template has an integer `version`, raised by the operator when it changes any field. **A workspace keeps the template version it was created with** (recorded in
`workspaces.json`, ADR-038 6.4) until it is updated; an update is an explicit operator action, never a side effect of editing the file. **An update that removes an option the workspace chose**
(a preset, an app, a registry, a hook, an egress domain it used) **asks again** (the template's `questions` for that option) and does not proceed on a guess; an update that only adds options
changes nothing until the operator picks them. A workspace whose template disappeared keeps running on its recorded version and is listed with `template_missing`.

## 3. The toolchain from the repository (D84 items 2, 3, 4, 5)

### 3.1 The order

For a workspace of the trusted **`dev`** template:
1. **`devcontainer.json`** (and the Dockerfile and features it names) in the repository, if present;
2. else **detection** from `go.mod`, `package.json`, `pom.xml` or `build.gradle`, `Cargo.toml`, `pyproject.toml` or `requirements.txt`;
3. else the **polyglot** image.

A conflict between the sources (a `devcontainer.json` and a different detected language) is resolved by the order above, and the choice is recorded in the workspace's record so it can be
shown; it is never decided silently twice differently.

### 3.2 Where it is built

**Outside the workspace, on the rootless `cirak-ws` daemon, never Docker inside a workspace** (D84 item 2; the workspace has no daemon and no socket, ADR-038 7.3). The build runs as a
separate step of create, before the workspace container exists:
- the **build context is a copy of the repository** at the workspace's commit, in a directory owned by `cirak-ws`, with **no Cirak secret in it** (no token, no `gh_dir`, no password file);
- the build has the template's **resource limits** and a **build egress policy**: the registries of the template (3.5) and, for `devcontainer` features, the hosts the feature spec needs, through
  the same egress proxy mechanism as the workspace (ADR-038 7.4); a build step that needs a host outside the list fails and says which host;
- the result is an image **recorded by digest** (ADR-038 section 5, 10.3: the Bridge never starts a tag); the workspace is created from that digest.
- **Cache by the hash of the inputs:** the key is the SHA-256 of the `devcontainer.json` bytes, the Dockerfile bytes, the feature list and their versions, the base image digests, the preset
  and the template version; the same inputs reuse the image, a changed input rebuilds. A cache entry is an image digest and a timestamp, not a path; entries older than a bound are pruned by the
  watermark of ADR-038 7.6.

### 3.3 Lifecycle hooks

`postCreateCommand` and the other `devcontainer.json` lifecycle commands run **inside the workspace after it starts** (never in the build), as the workspace's own user, under its limits, its
egress allowlist and its (absent) secrets. Their output is captured, bounded and shown, never trusted as instructions. A hook that fails leaves the workspace `failed` with the hook named
(ADR-038 6.1: never auto-deleted). The `untrusted` template runs **no** repository hook.

### 3.4 Presets

`go`, `node`, `java`, `rust`, **`python`**, `polyglot`; more by template. A preset is an image the operator builds from `deploy/workspace-images/` with pinned base digests (ADR-038 10.3) and
that carries the language toolchain; detection (3.1 step 2) selects one, a template can force one. `polyglot` carries several toolchains and is the fallback. A preset's image is referenced by
digest like any other (section 5 of ADR-038).

### 3.5 Registries (D84 item 4, as corrected)

**Global registries are used as before**: Docker Hub, `mcr.microsoft.com`, `ghcr.io` and others, by **both** `dev` and `untrusted` (each template lists what it may reach in `registries`).
**Our own registry is an additional trusted source, not a gate:** an image or feature may come from it, and the operator may mark digests there as trusted for the `dev` template; an image
from a global registry does **not** have to pass through it. **No registry product is chosen or planned here.** What the design needs from "our own registry" is only the ability to pull by
digest over TLS with a credential held by the Bridge side (never in a workspace); nothing in this record depends on which software provides it.

### 3.6 The `untrusted` template

For a repository that is not trusted (an outside contribution, an unknown project):
- **repository Dockerfiles and `devcontainer.json` are ignored** (no build from them, no features, no hooks); the image comes from **detection and presets only**;
- **no GitHub write token** (no `gh_dir`; a read-only clone made on the host by ADR-033's clone step);
- a **tight egress list** (the model's API and the minimum; no package registries unless the operator adds them);
- **hidden from Chat by default** (`hidden_from_chat` true), so Chat cannot start an untrusted workspace by naming it;
- the same container flags as every workspace (ADR-038 7.3), with the lower limits the template sets.

### 3.7 Threat model rows (added to ADR-038 10.2 and 10.5)

| Capability | `dev` template | `untrusted` template |
|---|---|---|
| Repository build files run code **at build time** (a `RUN` step, a Dockerfile `FROM`, a devcontainer feature's install script) | **Accepted for `dev` by D84.** Bounded: built on the rootless daemon as `cirak-ws` (an escape lands there, never as root), outside the workspace, no Cirak secret in the context, limits and an egress allowlist for the build, the image recorded by digest, never Docker inside a workspace | **Not possible:** the repository's Dockerfile and `devcontainer.json` are not read |
| Repository hooks run code **inside** the workspace (`postCreateCommand`) | Runs under the workspace's limits, egress and absent secrets; output bounded | No hook runs |
| A feature or base image pulled from a global registry is hostile or changed | The digest is recorded after the build; a base image is pinned by digest when the template pins one; a tag-only `FROM` is a **residual** (the build follows it once, the result is then fixed by digest) | Presets only, built by the operator from pinned digests |
| Our own registry is compromised | An additional trusted source: a compromise there affects only what the operator marked trusted; it is not a gate, so it cannot block global pulls and does not widen them | Not used unless the template lists it |

**Residuals (stated, accepted only by the maintainer, which D84 did for `dev`):** a malicious repository build step can run code on the rootless daemon's user, with the network the build
allowlist gives it, before any workspace exists; a base image reachable only by tag can change between builds.

## 4. Cirak's own parts and VS Code (D84 item 6)

**Cirak's parts come from a read-only volume**, not from the image: **code-server**, the **workspace agent** and the **pinned Claude CLI**. The volume (Docker: a named volume or a bind of a
directory owned by the operator; Kubernetes: a read-only volume or an image volume) is mounted **read-only** at a fixed path in every workspace, so **any devcontainer image works** and
ADR-038 W4's open question (1) of task #1166 ("getting the wrapper into the image: a fixed path the image's builder must provide") is answered differently: the wrapper `cirak-ws-run` of U4 (a)
also comes from the volume. The volume's content is **pinned by digest** and recorded in the template (`apps`), built by the operator like an image (ADR-038 10.3), and never writable from a
workspace. **UNVERIFIED:** whether a read-only volume mounted into an arbitrary devcontainer image runs there (the image's libc, an `ldd`-clean static build is the intended answer: the agent and the
wrapper are static Go binaries; the pinned Claude CLI and code-server may not be); slice VP1 (section 7) settles it. **Outcome:** an app that cannot run from the volume in a given image is
refused at start with the reason; that image is then not usable with that app, and nothing falls back to installing into the image.

**VS Code.**
- **code-server inside each workspace**, reached **through the console gate** (ADR-031, ADR-037): **no published port**, not even on loopback (ADR-038 7.4). The same Unix-socket forwarder
  pattern of ADR-038 7.4 carries it: the gate's upstream is a per-workspace socket under the Bridge's 0700 directory that the provider forwards to the code-server port; ADR-031's single
  `console.code_url` becomes a per-workspace target resolved from the Bridge's own record, never from a request value (ADR-031 invariant 5). **That is an amendment of ADR-031** and lands with
  its slice, not here.
- **VS Code Desktop over SSH through the agent, later:** the workspace agent would carry an SSH-shaped channel. It is **not designed in this record** beyond the sentence above; it needs its own
  ADR (host keys, authentication, the same gate).
- The ADR-037 attach (the first-party extension that opens a terminal attached to a session's harness) keeps working on the host; for a workspace it is the question of ADR-038 section 14.

## 5. The transcript (JSONL) source per mode (D83 item 5)

The console's transcript view is **the same in every mode**; only its **source** changes. The view itself is **ADR-041**, a separate task; this section fixes only the source interface and who
supplies it, so ADR-041 does not have to guess:
- **Host:** the file under the admitted configuration directory, read by the bounded tail reader of ADR-021 A1 / D70 (`claudecode.ReadTail`), as today.
- **Docker, Bridge on the host (pending DESIGN-QUESTION 2):** D83 item 5 says the transcript is streamed by the workspace agent in Docker and Kubernetes; this record **proposes** that, with the Bridge
  on the host, the workspace's `claude/` directory bind-mounted from `state_dir/<id>/` (ADR-038 4.3) stays a **file on the host** read by the same reader, with nothing streamed, until the maintainer answers.
- **Docker with Cirak as a container, and Kubernetes:** there is no host path. The **workspace agent streams the transcript** to Cirak over its connection: a read-only, bounded tail with the
  same limits as the file reader (the last bytes, the record cap, the per-line bound, the redaction and the control-character rules of D70), tagged with the workspace id; the Bridge never receives
  a path from the agent. A stopped or suspended workspace's transcript is served from the last snapshot the agent sent (or the artifact export, ADR-038 6.3), marked as such.
- **The interface:** a `TranscriptSource` with `Tail(ctx, workspaceID, sessionUUID, bounds)`; the host and bind-mount implementations read the file, the agent implementation reads the stream.
  DESIGN-QUESTION 2 asks whether the agent-streamed form should also be used for Docker with a host Bridge.

## 6. DESIGN-QUESTIONs for the maintainer (each with a recommendation)

1. **The single-writer scan inside a workspace.** ADR-035 section 4 (and D82) scans the **host's `/proc`** for an interactive `claude` that holds a session before the Bridge starts a run in it.
   The host's `/proc` does list a container's processes (PID namespaces are hierarchical), but the scan **does not match them**: under a rootless daemon the container's processes run under
   **subordinate uids**, so the same-uid filter of `HolderScan` skips them, and their `cwd` and `exe` are paths of the **container's mount namespace**, not of the host's, so they do not compare with the
   session's directory. A human who opens a terminal in the workspace's code-server (section 4) and runs `claude --resume` is therefore **invisible to that scan**. ADR-038's design covers the *attached human* only for **stop** (6.1: an exec instance the runner did not start), and a code-server terminal is **not** an Engine
   exec: it is a child of the code-server process inside the container, so even that signal does not see it. **The current design does not cover this.** *Recommendation:* the scan runs **in the
   workspace agent** (the same `HolderScan` rules, `/proc` of the workspace's own PID and mount namespaces, the same `comm` rule of D82, never `environ`), answered to the Bridge as `none`/`found`/`unknown`
   with the same fail-closed meaning; the attached-human signal of 6.1 is **the same answer**, not a separate exec listing. **Until the agent answers, Claude in a workspace does not ship** (it
   already does not ship without U4's stop path; this adds a second condition). Is the agent-side scan the intended design?
   **Answered (D86 item 2, 2026-12-19): yes, the scan runs in the workspace agent; Claude in a workspace does not ship before it.**
2. **The transcript for Docker with a host Bridge.** D83 says the transcript is "streamed by the workspace agent in Docker and Kubernetes". With the Bridge on the host, ADR-038 4.3's bind mount
   already gives a file the existing reader handles, and streaming would add a second path to the same bytes. *Recommendation:* keep the file for Docker with a host Bridge, and use the agent
   stream where there is no host path (Cirak as a container, Kubernetes), as section 5 states. Confirm, or ask for the stream everywhere?
   **Answered (D86 item 2, 2026-12-19): the file for Docker with a host Bridge, the agent stream where there is no host path (as section 5 states).**
3. **The template file version.** This record adds fields as `formatVersion` 2 and keeps version 1 loading. *Recommendation:* as written. The alternative is to keep version 1 and make every new
   field optional inside it, which hides which files know about versions of templates; say if you prefer that.
   **Answered (D86 item 2, 2026-12-19): `formatVersion` 2, version 1 keeps loading (as written).**
4. **A claim that names a template (Kubernetes only).** Section 1.3's Role is narrow only if a `SandboxClaim` can name a `SandboxTemplate` without a warm pool, which the pages read do not settle.
   *Recommendation:* decide nothing now; KS1 settles it from the CRD, and if it fails, the Role is the namespace-admin-equivalent one and this record says so.
   **Answered (D86 item 2, 2026-12-19): open until KS1 (nothing is decided now).**

## 7. Slices

ADR-038's W slices are unchanged in content except as noted. New slices are named so they do not collide with W, H, K and U.

| Slice | Content | "Does not ship" outcome where a fact is UNVERIFIED |
|---|---|---|
| **TW1** (extends W1) | the template file **format 2** (section 2): the field list, versions, the strict loader that still loads format 1, `workspaces.json` records the template version, "ask again" when an update removes an option | none: pure parsing and state, fakes only |
| **T1** | the **toolchain resolver**: order, detection (the five file families), the polyglot fallback, the `untrusted` rule (repository build files ignored), the input hash for the cache | none: the resolver is a pure function over a file listing |
| **T2** | the **build step**: the context copy with no secret, the build on the rootless daemon through the Engine API against the **fake daemon**, limits, the build egress policy, the recorded digest, the cache | **UNVERIFIED:** whether the Engine API build endpoint and BuildKit features run on the rootless daemon with the egress proxy in the path; the build does not ship until a W7-style live check shows it |
| **RG1** | **registry configuration**: the `registries` field, the global allowlist, "our own registry" as an additional trusted source by digest and a Bridge-side credential, TLS | none to start; no registry product is built or chosen |
| **VP1** | **Cirak's parts from a read-only volume**: the volume build and pin, the mount, the `apps` field, the wrapper from the volume (supersedes W4's image-supplied wrapper path), the start-time refusal of an app that cannot run | **UNVERIFIED:** each app running from the volume in an arbitrary image; an app that cannot is refused, never installed into the image |
| **CS1** | **code-server in the workspace** through the console gate: the per-workspace upstream socket, the ADR-031 amendment (per-workspace target resolved from the Bridge's record), no published port | depends on VP1; the gate amendment is its own reviewed change |
| **AG1** | the **workspace agent's** holder scan and attached-human signal (DESIGN-QUESTION 1), the transcript stream (section 5) | Claude in a workspace does not ship without the scan |
| **CC1** | the **Cirak container image and its compose or stack file**, the rootless-socket-only mount | **UNVERIFIED:** how a container user is allowed to use the rootless socket; the Cirak container does not ship without a mount that gives it that socket and no other daemon access (1.2 item 4) |
| **KS0** | the in-cluster **manifests** (`deploy/kubernetes/`: namespaces, quota, policies, the Role of 1.3, the Deployment, the Service) | **not scheduled** (ADR-038 9.2) |
| **KS1** | the **Agent Sandbox provider**: claims, the template reference, the states mapping, the dial-back agent endpoint | **not scheduled**; **UNVERIFIED:** a claim naming a template, resume timing, the lifecycle and snapshot pages; **UNVERIFIED:** mounting a **per-claim** Secret into a pod made from a shared `SandboxTemplate` (the API page was truncated and its summary says `SandboxClaimSpec` carries only a warm pool reference, not verbatim). **Outcome:** if a claim cannot carry a per-workspace Secret, the agent's credential must reach the pod another way (for example a per-workspace template, or a token the agent fetches over the dial-back with a one-time bootstrap the Bridge issues) or **KS1 does not ship** |
| **EP1** | credentials injected at the egress proxy (1.5, the second kept idea) | **not scheduled**; a direction, not a decision |

W slices that change: **W1** is extended by TW1 (the format); **W4** loses "the image provides the wrapper" for VP1's volume; **W5**'s attached-human signal becomes the agent's answer
(DESIGN-QUESTION 1); **K1** of ADR-038 is replaced by KS0 and KS1 and stays **not scheduled**.

## 8. Facts and their sources (read-only fetch, 2026-12-18)

Kubernetes **Agent Sandbox** (the official project site and repository):
- AS1 to AS5 (the kinds and what each is for): https://agent-sandbox.sigs.k8s.io/docs/ and https://github.com/kubernetes-sigs/agent-sandbox (README).
- AS6 (API groups `agents.x-k8s.io/v1beta1` and `extensions.agents.x-k8s.io/v1beta1`), AS8 (no explicit stability statement), AS15, AS18 to AS23, AS29: https://agent-sandbox.sigs.k8s.io/docs/api/
  (the page was truncated; the last part was a summary, so facts from it are marked as such: AS28).
- AS9, AS10 (gVisor by `runtimeClassName`): https://agent-sandbox.sigs.k8s.io/docs/use-cases/gvisor-isolation/. AS12 (Kata, on the home page): https://agent-sandbox.sigs.k8s.io/.
- AS26 (RBAC, namespaces, network policies and quotas apply as usual): https://agent-sandbox.sigs.k8s.io/docs/. AS31, AS32 (Kubernetes 1.25 or later, 1.29 recommended): the README.
- **Not read:** the lifecycle page, the snapshots page, the Kata page, the migration guide, the roadmap (AS25, AS37). Everything that depends on them is UNVERIFIED above.

GKE **Agent Substrate** (the page that the release notes link to; the two concept and how-to paths first tried returned 404 after a redirect to `docs.cloud.google.com`):
- GS1 to GS6: https://docs.cloud.google.com/kubernetes-engine/ai-ml/about-agent-substrate.md.txt (GKE Standard 1.37 or later; Actors; snapshots; the use cases).
- GS7 (generally available for GKE Standard 1.37 or later, 2026-11-09): https://docs.cloud.google.com/kubernetes-engine/docs/release-notes (a summarised part of a very long page).
- Related pages named by the page and **not fetched**: the install guide, the infrastructure design page, the agent-workloads architecture comparison, the Agent Sandbox on GKE page, and the open source repositories.

## 9. Consequences and limitations of this record

- **Design only.** No code, no test, no live call. Nothing here changes a default or a shipped behaviour.
- **UNVERIFIED, each with its outcome in section 7:** the rootless socket from a container (CC1); a per-claim Secret mounted into a pod from a shared template (KS1); Agent Sandbox claims naming a template, resume timing and the lifecycle and snapshot behaviour (KS1);
  the build on the rootless daemon with the egress proxy (T2); Cirak's apps running from a read-only volume in an arbitrary image (VP1); the agent-side holder scan (AG1).
- **The Kubernetes form is a design, not a plan:** ADR-038 9.2 gates it, and the Agent Sandbox project is `v1beta1` with no stability statement in the pages read.
- **Repository build files run code at build time for `dev`.** That is D84's accepted trade-off; it is bounded in 3.7 and not removed.
- **ADR-041** (the transcript view) and the ADR-031 amendment for per-workspace code-server are **separate tasks**; this record only fixes the interfaces they will use.
- No registry product, no Terraform and no Coder code appears here; Coder is AGPL and only ideas are taken (ADR-038 X6).

## As built: TW1, the template file format 2 (task #1314, D84 item 1, D86 item 2 DQ3)

`internal/workspace/format2.go` and `templates.go`, `internal/overlay/workspaces.go`. Pure parsing and state: nothing calls a daemon or a registry, and nothing reads the new fields yet (the resolver, the build and the apps are T1, T2 and VP1).
- **Loader.** `formatVersion` 1 loads **unchanged** (golden files in `internal/workspace/testdata/format1` were produced by the loader of `main` before this change; a format 1 template has `Version` 1 and every new field at its zero value); `formatVersion` 2 loads the fields of section 2, each validated strictly (unknown, duplicate, miscased and `null` refused; nested objects too); any other `formatVersion` is refused. A format 2 key in a format 1 file is an unknown key.
- **Fields as built.** `version` (1 to 1000000, required); `provider` (`docker`, `kubernetes`; `CheckProvider` refuses a root whose provider differs); `description_for_chat` (1 to 200 bytes, printable, **no `/` or `\`** so it is never a path); `hidden_from_chat`; `toolchain` (`source` devcontainer, detect, preset or image; `preset` required with the source `preset` and refused otherwise); `registries` (`global`, `own`: at most 16 distinct lower-case `host[:port]/repo` names, no scheme, tag or digest); `apps` (`code_server`, `agent`, `claude_cli`: booleans); `limits` (the four ADR-038 section 5 numbers and bounds, **required, no defaults**); `egress` and `secrets` as in format 1; `lifecycle` (`idle_stop_minutes` 10 to 1440, `dormant_after_days` 1 to 365, `delete_after_days` 7 to 365, `hooks` `none` or `repository`; ADR-038 6.6 ranges; absent means the provider default, delete off); `ready_pool.size` (0 to 8); `questions` (at most 8; `id`, `prompt`, a closed list of 2 to 8 `answers`, a `default` among them). `ChatNames` and `ChatDescription` are what `list_catalog` may show (not hidden, with a description).
- **Versions and "asks again".** `workspaces.json` stays at file version 1; a record gains `template_version` (absent means 1: every earlier file), `options` (the canonical names of `workspace.Options`: `toolchain:...`, `app:...`, `registry:...`, `egress:<host>`, `hooks:repository`) and `asks_again`, written only when present, so a record without them is byte-identical to before. `PlanUpdate` compares what a workspace chose with a new template: an option the workspace chose and the new template no longer offers is **Removed**, the plan **asks again** (the new template's question ids) and does not proceed; options only added change nothing. `MarkAsksAgain` records the removal and changes nothing else; `AcceptTemplateUpdate` is the one explicit step that moves the version (it must rise) and clears the question.
- **DESIGN-QUESTIONs the text left open (decisions taken, to confirm).** (1) *Where the limits live in format 2:* the table names `limits`, section 5 has the four numbers at the top level; as built, format 2 takes the `limits` object and **refuses** the top-level keys (one way to say it). (2) *`image` in format 2:* required (digest-pinned) without a toolchain or with the source `image`, **refused** beside another source (the image then comes from the build or a preset). (3) *`lifecycle.hooks`:* the text names "the hooks of 3.3" but they come from the repository; as built the template only says `none` or `repository` (the `untrusted` template says `none`). (4) *What "options a workspace chose" are:* the template's own option set at creation, recorded in `options`; the answers to `questions` that narrow it are a later slice's. (5) *A format 1 file offers no chat listing* (no description). The `template_missing` listing is not built here (it needs the registry of workspaces against a loaded file).
- **Limits.** An older binary reading a `workspaces.json` that holds the new keys refuses it as an unknown key (fail closed, host roots unaffected); no such file exists until a provider writes one.

## As built: RESOLVER, the toolchain resolver (T1, task #1315; review fixes #1340)

`workspace.ResolveToolchain` (`internal/workspace/resolver.go`): a pure function over a file listing (no I/O, no clock, no daemon, no network). Order and results as 3.1 and 3.4 say; several detected families resolve to `polyglot`; a forced preset wins over the repository and over `untrusted`; `untrusted` never reads or hashes repository build files; the cache key (3.2) is a domain-separated, length-prefixed SHA-256.

**Limitations as built.**
- Only the two root devcontainer locations count (`.devcontainer/devcontainer.json`, then `.devcontainer.json`); `.devcontainer/<name>/devcontainer.json` is ignored. When both root locations exist the second is recorded in `Ignored`.
- Detection is by root-level file name only (never contents); `build.gradle.kts` is detected as `java` in addition to the ADR's list.
- It is not wired to the template loader yet (TW1's loader will call it) and does no I/O: the caller passes regular files only, with bytes read without following links, and bytes for the devcontainer.json and for the Dockerfile it names (a named Dockerfile with no bytes is refused).
- A devcontainer.json with `dockerComposeFile`, the legacy `dockerFile`, or neither `image` nor `build.dockerfile` is refused (`ErrDevcontainerShape`), never resolved as an empty devcontainer. Malformed JSON is an error for a trusted workspace, never a fallback to detection.
- The base digests are sorted, so their order does not change the key. A duplicate key in the devcontainer.json is covered because the raw bytes are hashed.
- `Ignored` records what lost: lower-order detections, the second devcontainer location, and the repository's devcontainer and Dockerfile when a forced preset or `untrusted` wins.

**Open question for T2 (DESIGN-QUESTION, no D-item changed).** The key follows the text of 3.2 (devcontainer.json, Dockerfile, features, base digests, preset, template version) and so omits the **build context**: a Dockerfile that `COPY`s a repository file keeps its key when that file changes, and the cached image is stale. T2 must either add a digest of the build context to the key or state this residual; this slice does not change the key.

## As built: RG1, registry configuration (task #1344, D84 item 4 as corrected, section 3.5)

`internal/workspace/registries.go` (and `settings.go`, `internal/config/schema.go`, `cmd/cirak/workspace.go`). **Validation only: nothing pulls, dials a registry, reads a credential or talks to a daemon** (the package still imports no `net`, `syscall` or Docker code; a test pins it). No registry product is named, chosen or assumed; the word "registry" means any OCI registry reachable over TLS.
- **Two keys**, both guarded, both **only with `workspace.provider` docker** (with the host provider they are refused, not ignored): `workspace.registry_allow` (a comma list of at most 32 distinct lower-case `host` or `host:port`, no scheme, path or user: the **global allowlist**) and `workspace.own_registries` (a JSON array text of 1 to 8 objects `{"host": ..., "credential_file": ...}`, each key closed, no duplicate or unknown key). Absent `registry_allow` means **no restriction**: global registries stay usable as before; set, it lists exactly the global hosts an image may come from (Docker Hub is `docker.io`; an image name with no host is Docker Hub). A host is either global or own, never both (refused at load). The config now has **84 keys** (was 82).
- **Our own registry is an additional trusted source, never a gate.** A template's `registries` (TW1) is `{ "global": bool, "own": ["<host>/<repo>", ...] }`: each `own` entry must name a host of `workspace.own_registries` (else the template is refused **by name** at startup and by `cirak config check`), and an image under it must be in that repository path (a path **prefix at a component boundary**: `team` allows `team/go` and `team/a/b`, not `teamx/go`). A template **without** `registries`, and a template with `global: true`, still reach global registries (checked against `registry_allow` when set) **without** going through the own registry; a template with `global: false` reaches only what it lists. A host that is configured as an own registry is **never** reached as a "global" one by a template that does not list it. `Settings.EffectiveRegistries(template)` is that per-template answer; `Effective.CheckImage(image)` says `own` or `global` or refuses. The `untrusted` template needs no special case: it keeps the global list (`global: true`, bound by `registry_allow`) and reaches no own registry it does not name.
- **By digest.** Every image checked is `name@sha256:<64 lower-case hex>` (the TW1 `validImage` rule): a tag, a tag next to a digest, another algorithm or a short digest is refused, for global and own images alike. `CheckTemplateRegistries` checks each template's `image` this way at startup (after the templates file and the roots' templates, before the daemon socket check).
- **The credential is a Bridge-side file reference, never a value.** `credential_file` is an absolute clean path (optional: absent means an anonymous pull). A credential **value** has no field: `password`, `token`, `auth`, `credential`, `username`, `secret` and every other key are refused as unknown, and no refusal repeats a value (tested with fake values). `CheckOwnRegistryCredentials` checks the file by `Lstat` only: a **regular file** (a link or a directory is refused), owned by the process user, no access for group or others (mode 0600 or 0400), 1 to 4096 bytes. **The file is never opened here**; the pull step (a later slice) reads it, and nothing writes it to a template, a workspace, a log or an error.
- **TLS is required.** `host` has no scheme and there is **no insecure switch** (`insecure`, `plain_http` and the like are unknown keys). A loopback registry is a host like another and must also serve TLS.
- **DESIGN-QUESTIONs (decisions taken, to confirm).** (1) *A plain-HTTP loopback registry:* section 3.5 says "over TLS" and allows no exception, so there is none; a developer who runs a local registry without TLS cannot use it. If the maintainer wants one, the shape would be an explicit `insecure_loopback: true` per own registry, refused for any host that is not `localhost`, `127.0.0.0/8` or `::1`, with an audit line at startup; *recommendation:* keep none until a real need appears. (2) *`credential_file` optional:* an own registry that allows anonymous pulls needs no credential; *recommendation:* as built (optional). (3) *"Trusted digests" for the `dev` template:* section 3.5 says the operator "may mark digests there as trusted"; as built the **repository prefix** a template lists is the trust and every image is digest-pinned, but there is no per-digest allowlist (it would be a list the operator edits for every build); *recommendation:* leave per-digest trust to T2, where the build records the digest it produced. (4) *Docker Hub aliases:* `index.docker.io` and `registry-1.docker.io` are different host names to this check; an operator who uses them lists them. (5) *IPv6 literal hosts* (`[::1]:5000`) are not accepted.
- **Limits.** No pull, no TLS or credential test against a real registry, no registry client (T2 and the pull step); the allowlist is checked against the images a template **names**, not against images a build or a preset resolves later (T1, T2 must call `CheckImage` on those). A credential file's content (a username and a password, or a token) and its format are the pull step's to define.

## As built: T2, the build step against the fake daemon (task #1376, section 3.2)

`internal/workspace/imagebuild`. **Everything is tested against a fake Docker Engine over a Unix socket; nothing ran against a real daemon, a network or a registry, and nothing pushes.** The package imports only the standard library and `internal/workspace` (a test pins it, and that only `client.go` and `build.go` touch `net`). It is **not wired** into create, a template or a config key yet: a later slice calls `Builder.Build` with the resolver's `Resolution`.
- **Which resolutions build.** Only `SourceDevcontainer` with a Dockerfile. A preset, a detection, the polyglot image and the `untrusted` rule (the resolver never returns a devcontainer source for it) have **nothing to build** here (`ErrNothingToBuild`): their images are the operator's, by digest. A `devcontainer.json` that names only an `image` also builds nothing. **Devcontainer features are not built:** their reference hosts are checked against the policy first (the build "says which host"), then the step answers `ErrFeaturesNotBuilt`.
- **The context copy** (`CopyContext`, `WriteTar`). A copy of the repository in a fresh `0700` directory made by `os.MkdirTemp` under the build user's `WorkDir` (which must be an absolute `0700` directory of the same uid), removed after every build. An **allowlist of kinds**: regular files and directories only (a symlink, a pipe, a socket, a device is left out and recorded; the source is opened once with `os.OpenRoot` and every directory listing and file open goes through that handle, so no path component is followed out of the source; a directory is read only if it is still the one the walk saw, and files are opened `O_NOFOLLOW` and compared with `os.SameFile`). A **denylist of names**, compared after lower-casing and trimming trailing dots and spaces, at any depth: `.env`, `.env.*`, `.netrc`, `_netrc`, `.npmrc`, `.pypirc`, `.git-credentials`, `.htpasswd`, `credentials(.json)`, `.dockercfg`, `id_rsa`, `id_dsa`, `id_ecdsa`, `id_ed25519`, `token`, `secrets.json`, `secret.txt`, the suffixes `.pem .key .p12 .pfx .jks .kdbx .password .token`, and the directories `.git`, `.ssh`, `.aws`, `.gnupg`, `.docker`, `.kube`, `.claude` and `gh_dir`, and the paths `.config/gh`, `.config/cirak`, `.config/opencode` and `.local/share/opencode` at any depth (every file below them is recorded as omitted, none copied); since review #1388 also the names `.envrc`, `.vault-token`, `kubeconfig`, `.terraformrc`, `.s3cfg`, `.boto` and `.claude.json`. Names that only resemble these (`environment.go`, `monkey.go`, `token_test.go`) stay. A **content scan** of every copied file for a PEM private key header, `gh[pousr]_` tokens, `github_pat_`, `sk-ant-` and an AWS access key id: a hit **refuses the whole copy** (`ErrSecretInContext`, naming the path, never the content). **Protected paths** (the Bridge's token file, a `gh_dir`) passed by the caller: a source that is or lies inside one is refused, a file at or under one is left out, and so is a **hard link** to one (compared by device and inode), and **a hard link to a file inside a protected directory** (a `gh_dir`): the protected directory is walked once, without following a link, and the device and inode of every regular file under it are collected (walked, bounded: past 100000 entries, or on an unreadable entry, the copy is refused, never half checked). Limits: files, bytes per file, bytes in all; a refused copy removes what it wrote. The tar is deterministic (sorted, regular entries, owner 0:0 without names, time zero, mode 0644 or 0755), written **from the manifest** (a file not in it is never written, and one whose content changed since the copy is refused by its digest).
- **The cache key now covers the build context** (the open question the resolver left to T2, #1334 and #1339): `CacheKey(inputHash, contextDigest)`, a domain-separated, length-prefixed SHA-256 over the resolver's input hash and the digest of the copied context (names, the executable bit and contents; never times, owners or omitted files). A `COPY`ed repository file that changes therefore rebuilds. An entry is **a digest and a time** in a `0600` file written atomically (a strict loader: closed fields, no duplicate key, valid keys and digests, a private regular file, at most 256 entries); `Prune(maxAge)` is there for the watermark of ADR-038 7.6 and is **not called by anything yet**. A hit is **verified by an inspect** of the digest before it is used; a missing or different image is a miss and the entry is dropped.
- **The Engine API shape** (`client.go`, `allowedCall`). The client can send exactly `POST /build` and `GET /images/sha256:<64 hex>/json`. The build query has a closed set of keys: `dockerfile` (a clean relative path), `rm=1`, `forcerm=1`, `nocache=1`, `memory`, `memswap` (equal to `memory`: no swap), `cpuperiod=100000`, `cpuquota`, `shmsize`, `networkmode` (`none` or `default`) and `buildargs` (only `HTTP_PROXY` and `HTTPS_PROXY`, each `http://host:port`). **Never** a `t` tag, `pull`, `remote`, `cachefrom`, `target`, `squash`, `extrahosts`, a duplicate key or another network mode; **no registry credential header** (X-Registry-Config is never sent). The context is streamed as `application/x-tar`. The provider's own `docker.Engine` is **unchanged** (its allowlist still refuses a build): the build is a separate client with its own allowlist, so adding a build call to the provider is a deliberate step, not a side effect.
- **Limits** (`Limits`, all required): memory, CPU, timeout (applied to the call and the stream), shm, and the bounds on the context, the output stream (read through a limited reader; over it is `ErrOutputLimit`) and the built image's size (`ErrImageTooLarge`, not cached). A limit that is missing or out of range refuses before the daemon is asked.
- **The build egress policy as data** (`EgressPolicy`): the template's registries plus the hosts a feature needs plus an optional proxy; a valid host is lower-case DNS or IPv4 with an optional port, never a scheme, path, user, wildcard or IPv6 literal; `Render()` is the sorted one-per-line list a proxy is configured from, `Digest()` identifies it. **Before any daemon call** `BaseHosts` reads the hosts the Dockerfile *names*: every `FROM` (a stage alias and `scratch` are not hosts), `COPY --from=<image>`, `RUN --mount=...from=<image>` and the host of an `ADD <url>`, plus the devcontainer's image and feature references; a reference that cannot be resolved without running the build (a `$` variable) is **refused**, never skipped; `Check` fails naming the first host outside the policy. With **no proxy** the build gets `networkmode=none`; with one it gets `default` and the proxy as build arguments (advisory only: see the first Limitation; **proxy mode is UNVERIFIED and not for production**).
- **The recorded digest.** The image ID the stream reports **exactly once** (`sha256:<64 hex>`), confirmed by an inspect that answers the same `Id` and a size within the limit, is the result and the cache value; zero, two or a malformed ID is `ErrDigest`. The daemon's own text (an error line, a status body) is read and **dropped**: no error carries it.
- **Residuals recorded, not hidden.** A tag-only base image is returned in `Result.Residuals` (3.7: the build follows the tag once, the digest then fixes the result).

**Limitations as built (UNVERIFIED stays UNVERIFIED).**
- **Whether the build endpoint and BuildKit features run on the rootless daemon with the egress proxy in the path is not shown** and is not claimed: this is the classic builder shape (`v1.41`, `v1.44` since task #1755), and the build does not ship until a W7-style live check. How `networkmode=default` plus build arguments meets the per-workspace proxy of 7.4 (a workspace does not exist yet at build time) is open.
- **This slice does not enforce a `RUN` step's network.** With a proxy the build runs on the daemon's default network and the proxy variables are advisory (a step can ignore them and connect directly); with no proxy the build gets `networkmode=none`. Enforcement needs the network isolation of 7.4 (UNVERIFIED). The pre-flight covers what the Dockerfile names (images, `ADD` urls), not what a script fetches. **The proxy mode is UNVERIFIED and not for production**; whether to disable it until 7.4 is shown is a maintainer decision (DESIGN-QUESTION on #1400), not taken here.
- The context root is the repository root and the Dockerfile path is the resolver's; a devcontainer `build.context` or `build.args` is not read. Empty directories are not copied.
- The recorded digest is a local image ID (`sha256:...`), which the provider's `validImage` (`name@sha256:...`) does not accept yet: wiring create to use it is a later slice.
- The cache file's entries are an image digest and a time; whether the image still exists is asked of the daemon on every hit. No pruning runs and the build cannot delete an image (the client has no such call), so an oversized or superseded image stays until the operator's watermark removes it.
- The secret denylist and the content shapes are a floor, not a proof that a repository holds no secret: a token in another shape, in an archive or encoded is not seen.
- **DESIGN-QUESTION (decision taken, to confirm; no D-item changed):** a secret-shaped *content* hit refuses the build rather than omitting the file, so a repository fixture that contains a PEM header makes `dev` builds fail until it is renamed or removed. *Recommendation:* keep refusing (omitting a file silently would change what is built); a template-level allow for a named fixture can be added later.

## As built: VP1, Cirak's parts from a read-only volume (task #1377, section 4)

Provider-side and against fakes only (an in-memory tree, the fake file system, the fake daemon); **no real daemon, no image, no host** (W7). The Bridge does not use the Docker provider yet.

- **The volume and its pin.** The volume is a directory the operator builds like an image: `bin/cirak-ws-run` (the wrapper of U4 (a)) whenever the template enables any app, and `bin/claude` (`apps.claude_cli`), `bin/cirak-ws-agent` (`apps.agent`) and `bin/code-server` (`apps.code_server`), each a regular executable file. `docker.VolumeDigest` is its pin: sha256 over the sorted listing, one line per directory (`d <path> <perm>`) and per regular file (`f <path> <perm> <size> <sha256 of the content>`). It **refuses** a tree that is not clean: a link, device, pipe or socket, a set-uid, set-gid or sticky bit, any entry writable by group or others, over 20,000 entries, a file over 1 GiB or a tree over 4 GiB. The pin is the template's new **`apps.volume`** key (`sha256:<64 lower-case hex>`, optional in the file, the strict loader refuses any other shape); a template that enables an app without a pin, or a provider without `Config.AppsDir`, refuses at create with `FORBIDDEN apps_volume`. The tree is re-checked against the pin **at create, at start and whenever a Claude spawner is made** (the cost is one read of the volume each time).
- **The mount.** `BuildBody` gets the volume's host directory and adds one bind of it at **`/opt/cirak`, read-only**, to every body of a template with apps (and to none other); a test walks every combination and refuses a mount that carries the volume writable. `Config.AppsDir` is checked when the provider is made: absolute and clean, **outside** `state_dir` and not containing it, a real directory (never a link) owned by the Bridge's uid, not writable by group or others, with every ancestor root's or the Bridge's, not a link and not writable by group or others (as the socket's ancestors, 7.1); otherwise `FORBIDDEN apps_volume`.
- **The wrapper from the volume (W4 superseded).** `DefaultWrapper` and `DefaultClaude` (the image's `/usr/local/bin/...`) are gone. The Claude spawner runs `/opt/cirak/bin/cirak-ws-run run ... -- /opt/cirak/bin/claude`, and `ClaudeSpawner` is refused with `apps_volume` for a template that does not enable `claude_cli` or whose volume is not the pinned one: **there is no fallback to an image path**. The W4 tests were updated (their rig now pins a volume), not deleted; the start-time probes are not counted among the run's execs.
- **The start-time refusal.** After the container starts, `Start` runs in it `cirak-ws-run version` (a new fixed command of the wrapper: it prints `cirak-ws-run 1` and exits 0; `cirak-ws-run 2` from ADR-038 A5 PT5, task #1812, the wrapper that relays application ports; the probe asks for exit 0 only) and `<app> --version` for each **enabled** app, in that order, one exec each (the allowlist is unchanged: they are the three exec calls of W4). An app that exits non-zero, prints over 4 KiB or ends abnormally refuses the start with **`FORBIDDEN app_cannot_run`**, the workspace is stopped again, and the refusal carries neither the program's output nor a path. A daemon that cannot run the probe at all is `workspace_unavailable` (not the app's fault). Nothing is ever installed into the image.
- **Tests and mutants** (the row names none; these are VP1's own): the digest is pinned by a computed number and changes with content, mode, path and entries; the unclean-tree table; the pin; the mount read-only in every generated body; the directory and ancestor refusals; the probes and the refusal for each of the four programs; the spawner's refusals. 29 mutants were run on the new code (the pin, the tree, the mount, the directory, the probes, the spawner, the loader): 28 are killed and one is **equivalent** (dropping the symlink test of the directory check changes nothing because a link's mode is never a directory).
- **Limits and UNVERIFIED.** (1) **UNVERIFIED:** each app really running from a read-only volume in an arbitrary image (the image's libc: the wrapper and the agent are static Go binaries; the pinned Claude CLI and code-server may not be): the probe is the answer at start, and no real image was tried. (2) The check reads a directory the operator owns and the container sees it read-only, but a path swapped between the check and the daemon's mount is not excluded (the ancestors are pinned, not locked). (3) A template that disappeared after create keeps the container it was made with and its volume is not re-checked at start (no pin to check against). (4) Only a bind of an operator directory is built, not a named Docker volume or a Kubernetes image volume. (5) `agent` and `code_server` have no binary yet: their `--version` is the contract the provider asks of them. (6) **DESIGN-QUESTION (decision taken, to confirm):** the pin sits in the template as `apps.volume` (section 2 says each app is "from the read-only volume at a pinned digest" and recorded in `apps`), one digest for the whole volume rather than one per app; confirm, or ask for a digest per app.

## As built: CS1, code-server through the console gate (task #1391, section 4)

- **Docker provider** (`internal/workspace/docker/codeserver.go`). `Config.CodeServer` (`CodeServerConfig{Upstream, Listen}`) turns it on; `Provider.CodeServer(ctx, id)` is the endpoint of a **running** workspace (the daemon is asked) whose template enables `apps.code_server`: `unix://<state_dir>/<id>/code.sock`, no credential. A template without the app answers like an unknown workspace (`workspace_unknown`); no configuration or no `Upstream` answers `provider_not_built` and no socket opens. The socket is the forwarder of 7.4 under its own name: `ListenForwarderAs(dir, name, ...)` takes only `opencode.sock` or `code.sock` (the OpenCode forwarder is the same function under the first name), in the workspace's 0700 directory, 0600, every connection checked with `SO_PEERCRED`. `Start` opens it, `Stop` closes it (before and after the container stops), and it dials the `Upstream` of **its own** workspace only. Code forwarders are kept apart from OpenCode's.
- **No port.** `CodeServerPort` is 8080 **inside the container's loopback**. No generated body carries a port key (the existing `CheckNoPorts` check and a test over every body sent for a code workspace), `BuildBody` has no field for one, and `CodeServerCommand()` binds `127.0.0.1:8080` only.
- **The gate** (`internal/console/codegate.go`): the ADR-031 amendment (section 12 of that record) is the contract: one route `/w/{workspace}/{path}` on the code host(s), the target from the Bridge's record by id (`RecordTargets`), the gates before the record, GET/HEAD/POST/PUT/DELETE and the WebSocket upgrade, the allowlist of forwarded headers, the **allow-list of response headers** (ADR-031 section 12: `Set-Cookie`, `Service-Worker-Allowed`, `Clear-Site-Data`, `Strict-Transport-Security` and the rest are dropped; `Content-Security-Policy: frame-ancestors 'self'` is added), one journal template. The dashboard's route table and the exact-route pin of `routes_test.go` are unchanged, and a test pins that the table names nothing under `/w/`.
- **Deep link.** `CodeLink.BuildWorkspace(admittedIDs, id)`.
- **Tests and mutants.** Tests in `codeserver_test.go`, `codeserver_linux_test.go` and `codegate_test.go`, written RED first against stubs. The mutants are in the report on #1391.
- **Limits and DESIGN-QUESTIONs (decisions taken, to confirm).** *The `Upstream` of (1) is answered by [ADR-038 A3](ADR-038-A3-upstream-into-a-workspace.md) (**ACCEPTED, D96**: option A, the exec-attach relay; task #1509; its slice UP1, the `relay` subcommand, is built in task #1530). A3 supersedes the allowlist remark below: the three exec calls exist since W4.* (1) **Not built:** the `Upstream` (how bytes reach code-server's port inside the container; an exec-attach relay needs the wrapper to gain a `relay` subcommand and the engine allowlist to change) and **starting code-server in the container** (`CodeServerCommand()` is the line; nothing runs it). Until then `CodeServer` answers `provider_not_built` in production. (2) **`--auth none`** inside the workspace: ADR-031 section 5 asks for code-server's own password beside forward-auth; here the only way in is the Bridge-owned 0600 socket behind the gate (no network address for a password to guard). Confirm, or ask for a per-workspace password file like OpenCode's. (3) **One origin for all workspaces** (`/w/<id>/` under one code host): code running in one workspace's editor shares the browser origin with another's (ADR-031 forbids wildcard hosts, so a host per workspace is not possible without an amendment). **This is an open risk, not a mitigated one:** a page served by workspace A runs on the shared origin and can reach `/w/B/` with the front proxy's credentials attached; no `Set-Cookie` header is passed and no `Cookie` is forwarded, but a script can still set cookies on the origin and the response allow-list does not separate workspaces. A real separation needs a host per workspace (ADR-031 amendment) or one open workspace at a time; deciding it is **a precondition for wiring the surface to a real console** (recorded, not decided here). (4) **UNVERIFIED:** code-server behind a stripped path prefix (`/w/<id>/` removed before it sees the request), its WebSocket `Host`/`Origin` comparison with the Host unchanged, and `--user-data-dir` under the read-only root's `/tmp`. (5) **Not wired:** the `cirak console serve` keys that build `Options.Code` (hosts, state directory, the record's adapter) and the dashboard link that calls `BuildWorkspace`; the record adapter to `workspace.Registry` is not written. (6) A running workspace whose socket does not exist yet resolves to nothing (404), and the console does not say why. (7) No live system, no real code-server, fakes only.
- **Review fixes of #1430 (reviews #1426 and #1427 on PR #1419).** *P2 (fixed):* the response side is an **allow-list**, not a two-header deny-list (ADR-031 section 12 lists it), with `Content-Security-Policy: frame-ancestors 'self'` added, one value of each security header, `Location` only relative or on the same code host, a 101 keeping the handshake only; tests with the hostile header set of both probes were written RED first. *P3 fixed:* ADR-031 "cannot plant a cookie" reworded (a script can still set cookies); `Delete` closes both forwarders (the code and the OpenCode one); tests for the CR/LF/NUL filter of `rewriteCode`, a `GET` with a body (400), `DisableKeepAlives`, and the second `closeCodeForwarder` of `Stop` (a `CodeServer` call that lands while the container stops); the one-origin wording is now an open risk with a precondition. *Deferred / not done, by instruction:* `Upstream` and starting code-server (DESIGN-QUESTION 1), `--auth none` (DESIGN-QUESTION 2; reviewer B's note that a code-server password rests on a session cookie that the gate does not pass is recorded for that decision), the origin model (DESIGN-QUESTION 3); `Content-Disposition` is left out of the allow-list on purpose (downloads are off), to be added if a use appears; whether code-server ever needs `%25` or `%2f` in a path stays UNVERIFIED.

## As built: CC1, the Cirak container image and compose file (task #1394), experimental, not supported

`deploy/cirak-container/` (`Containerfile`, `compose.yaml`, `.dockerignore`) and `docs/deploy/CIRAK_CONTAINER.md`: **experimental, not supported, not shipped**, marked so in each file's header and in the doc. No workflow, `.goreleaser.yaml` entry or channel builds or publishes an image (a test scans every workflow and the GoReleaser file), the release workflow is unchanged, and no base image digest is named because none was checked.
- **The image:** two stages. `FETCH_IMAGE` downloads the release archive, `checksums.txt` and the cosign bundle of the **tag given as a required build argument**, runs `cosign verify-blob` against `release.yml@refs/tags/<tag>` and the GitHub Actions issuer, checks the sha256 of the archive, and only then unpacks the one `cirak` file. The runtime stage (`RUNTIME_IMAGE`) copies that file and runs as the numeric user `65532:65532`. Nothing of the build context enters the image (an empty context by `.dockerignore`; a `COPY` or `ADD` from it is refused by a test); no secret, config or state is baked in; no port, volume or `EXPOSE`.
- **The compose file:** one service; one host path, the **rootless socket's directory** (`CIRAK_WS_SOCKET_DIR`, required), the numeric group that owns it (`group_add`, `CIRAK_WS_SOCKET_GID`, required), a named read-only config volume and a named state volume; `read_only`, `cap_drop: ALL`, `no-new-privileges`, a numeric non-root `user`, a `/tmp` tmpfs, no published port, no `privileged`, host PID, IPC or network, device or `cap_add`; the image is the required variable `CIRAK_IMAGE`. **`/var/run/docker.sock` and every other daemon socket or store are never named.**
- **Tests** (`internal/releasecheck/container_test.go`; files only, no daemon, no build): a parser for the plain YAML subset the compose file is written in (it refuses flow style, anchors, tabs, duplicate keys and multi-line scalars, so a lint never passes on text it did not read), the mount rules, the user and hardening rules, the secret scan (names and shapes), the Containerfile's order (verify, then unpack), its digest-pinned arguments, the empty build context, and the headers.
- **UNVERIFIED, kept (A1 1.2 item 4):** how a container user is allowed to use the rootless socket. `group_add` is one shape, **not shown to work**; the Cirak container **does not ship** without a mount that gives it that socket and no other daemon access. Also UNVERIFIED: a read-only root, the container's `HOME` and `XDG_STATE_HOME`, and the guarded key `workspace.docker.host` from the environment.
- **DESIGN-QUESTIONs (decisions taken, to confirm).** (1) *The socket shape:* a supplementary numeric group is the least change to the socket (no proxy, no mapped uid); alternatives are a socket proxy (a second component that would itself need review) or running the container as the `cirak-ws` uid (the container would then own the daemon's files). *Recommendation:* verify `group_add` first in a W7-style operator-run check; do not add a proxy before it fails. (2) *Base images:* none is defaulted or named, and the fetch image must bring `cosign`; *recommendation:* a later task chooses a minimal runtime and a fetch image and pins their digests after a live check. (3) *The preconditions of 1.2* (migration complete, the agent-side scan and transcript, state backed up) are **not** met today, so this file is a definition, not a deployment recommendation. (4) *The console gate and oauth2-proxy as containers* (the second process of the same binary) are not defined here.
- **Limits:** a text lint, not a run; the compose short syntax is the only volume syntax read; nothing was built or run.

**Review fixes of #1406 (task #1411), CC1 stays experimental, not supported, not shipped.** *P2-1 (fixed):* the one host path is now a **dedicated directory that holds only the socket**, mounted **read-only**, and the files and the doc forbid the rootless default directory (`$XDG_RUNTIME_DIR`, `/run/user/<uid>`), which also holds the user's D-Bus, rootlesskit's API and rootless containerd's sockets; the doc gives the daemon's `--host unix:///run/cirak-ws-sock/docker.sock`, the directory owned by the daemon's user, mode `0750`, a dedicated group, in the shape `CheckSocket` accepts; lint rules: the socket volume ends `:ro`, no volume names `/run/user` or `XDG_RUNTIME_DIR`, the required-variable message says "dedicated" and "only the socket". Added to the UNVERIFIED live checks: that the directory holds only the socket, and that a read-only bind mount still lets the container connect (not shown). *P3-1 (fixed):* `RUNTIME_IMAGE` is refused unless digest-pinned, as `FETCH_IMAGE` is (the argument is re-declared in the checking stage); `CIRAK_IMAGE` is "an image you pinned by digest" (compose cannot check it). *P3-2 (fixed):* `curl --proto '=https' --tlsv1.2`, the one-line `want.txt` check and `test ! -L cirak` are pinned by the lint. *P3-3 (fixed, UNVERIFIED):* the image pre-creates `/var/lib/cirak` owned by 65532:65532 so the state volume is writable on first use; that this is what the volume inherits is not shown. *P3-4 (fixed):* a lint rule makes the mounted directory equal the directory of `CIRAK_WORKSPACE_DOCKER_HOST`. DQ1 to DQ4 above stay with the maintainer.

## As built: AG1, the workspace agent's holder scan and attached-human signal (task #1390, D86 item 2 DQ1)

Against fakes only (a fake `/proc` behind `claudecode.ProcFS`, the fake daemon); **no real daemon, container or host**. The Bridge does not use the Docker provider yet, so nothing changes for a running Bridge.

- **One scan, shared.** `internal/workspace/wsagent.Agent` runs the same `claudecode.HolderScan` as the host (the same-uid filter, the family match, the node command line, the D82 `comm` rule with `(sd-pam)`, bash and systemd not candidates, `ProcFS` with no `environ` method) over the `/proc` of the workspace's own PID and mount namespaces, as the workspace user. The `/proc` reader is the Bridge's own: `OSProcFS` moved from `internal/claudewire` to the leaf package `internal/procfs` (unchanged apart from its package comment and the error-text prefix `procfs:`) (claudewire keeps the names as aliases) so that the static agent binary does not carry the Bridge's dependencies. The agent never counts itself (it runs from the family directory).
- **The agent binary** is `cmd/cirak-ws-agent`, the `bin/cirak-ws-agent` that VP1 already places on the read-only volume for `apps.agent`: `--version` (VP1's start-time probe) and `holders <dir> <nonce>`, nothing else. Its family is the volume's `bin/` (where `bin/claude` is; a test pins it to the provider's paths).
- **The channel.** In Docker mode the question is an Engine exec of the agent (ADR-038 D67 Q3: Engine API exec in Docker mode; the dial-back connection of 1.3 is KS1's and the same message goes over it): no environment, no stdin, no TTY, run from `/`, recorded as the runner's own exec (so it is never an attached human, a test looks while one runs). The answer is the exec's stdout, at most 1 KiB; stderr is dropped, and the whole stream (stdout and stderr) is bounded at 64 KiB; anything but exit 0 is no answer.
- **The answer** is one JSON line: `{"v":1,"dir":...,"nonce":...,"verdict":"none|found|unknown","holders":n,"at":<RFC 3339>}`. It echoes the question, carries a count only with `found` (at least one), and carries no pid, path, command line or process name. An incomplete or unavailable scan is `unknown`, never `none`.
- **Fail closed (the Bridge side, `wsagent.Check`).** Every question has a fresh 128-bit nonce. A start is allowed only on a well-formed `none` to **this** question, answered within the question's bound (the scan's 2 s plus 3 s) and with a time within 5 s of the Bridge's clock (the agent shares the kernel clock in Docker mode). Refused: no channel, no answer, a channel error or non-zero exit even with a good answer, a hung agent (cut at the bound), a malformed answer (not one compact JSON object, a byte outside it but one final newline (a space, CRLF, inner whitespace), over 1 KiB, an unknown or missing field, a key in another case (`encoding/json` matches keys without case, so the key set is checked exactly), a duplicate key, another version or verdict, a count that disagrees with the verdict, another directory, a bad time), a stale or future answer, a replayed answer (another nonce) and `unknown`.
- **The Bridge refuses a Claude start without it.** The Docker Claude spawner asks for the run's own working directory in the container **before** the sandbox probe and the run's exec; a refusal creates no run exec. `found` is `FORBIDDEN workspace_session_held`, every other refusal is `FORBIDDEN workspace_agent_answer`; neither carries the agent's or the daemon's text. `ClaudeSpawner` now needs `apps.agent` beside `apps.claude_cli` (a template with the Claude CLI and no agent is refused, `apps_volume`).
- **The attached-human signal is the same answer** (DQ1; W5's signal): `Provider.Attached` keeps the exec listing and, when the template enables the agent, asks about `/` (a claude anywhere in the container is a human: the Bridge's own runs already hold the workspace through the execution evidence). An agent that cannot answer freshly makes the signal unreliable, so the workspace is not stopped as idle. A workspace without the agent keeps the exec listing only.
- **The transcript stream (section 5) is next, not in this slice:** D86 item 2 DQ2 keeps the bind-mounted file for Docker with a host Bridge, and the agent stream is needed only where there is no host path (Cirak as a container, CC1; Kubernetes, KS1), neither of which exists yet.
- **Tests and mutants:** agent silent, non-zero exit, hung, malformed (24 shapes), stale, future, replayed and `unknown` each refuse, in `wsagent` and through the fake daemon with no run exec created; the D82 rule in the agent (`(sd-pam)`, bash and systemd not counted; claude, node, a version name or an unreadable `comm` counted); the same-uid rule; the agent never counts itself; every question has a new nonce; a bad directory is never sent. 30 mutants, all killed (three needed tests added: an unknown field in place of a missing one, the question's exec counted as a human, and the attached signal keyed on the Claude CLI instead of the agent).

**Limitations (UNVERIFIED stays UNVERIFIED).**
- **Not run in a real container:** that the rootless daemon's exec gives the agent the workspace's own PID namespace and a readable `/proc` for the workspace user's processes is UNVERIFIED (W7-style live check); Claude in a workspace does not ship before it.
- **Start-time only, not host parity:** the host guard also rescans every 30 s during a worker run and interrupts its own child when a new holder appears (`runner.watchHolders`, ADR-035 section 4); AG1 asks **only before a start**. A human who runs `claude --resume` in the workspace after a run began is not seen until the next start (the attached-human signal protects only stop). A mid-run question is not made because the Bridge's own running Claude is not excluded (next item), so it would always be found; it needs the wrapper to report its child's pid in the workspace's namespace (review #1408 P2-2).
- **The Bridge's own runs are not excluded:** inside the container the Bridge cannot map its runs to pids, so the wrapper and Claude of a running Bridge run whose directory relates to the next start's count as holders, and a second start in the same workspace while one runs is refused (`workspace_session_held`, retryable in effect). Excluding them needs the wrapper to report its child's pid in the workspace's namespace.
- **The family is the volume's Claude:** like the host rule, a claude a human installs elsewhere in the image (`npm i -g`) is not a candidate. Counting any process whose `comm` is `claude` would change D82's candidate rule and is not done here.
- **Same-uid trust:** the answer is as trustworthy as the workspace user's own processes (they could disturb the agent), which is the host scan's boundary too.
- The runner turns any spawner error into a spawn failure; mapping `workspace_session_held` to the runner's retryable `SESSION_BUSY` belongs to the slice that wires workspaces into the runner.
