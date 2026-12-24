# ADR-022 Amendment A1: workspaces for cloned projects (D114)

Date: 2026-12-24. Status: **PROPOSED** (task #1796, part 1 of 3; **D114**, the maintainer, 24 Dec: the console and Chat may make a workspace for any repository the Bridge has cloned, without a file edit). Needs two security reviews (A and B) before any code. It **amends ADR-022 section 3** (what `create_session` admits), **completes ADR-038 A6 3.2 (a)** (which named the binding and left its rules to this record) and **adds the content step** that A6 and WIRE-1b do not have: a new workspace starts with an **empty** `/work`.

**Evidence base.** Facts are read from `main` `c1dbdc4` (2026-12-24), cited by file. Nothing was run against Docker, a container, a live Bridge or a real repository; every statement about runtime behaviour is **UNVERIFIED** and says so. Where this record differs from ADR-038 A6 it says what changes in A6 (section 9).

## 0. Summary

| # | Topic | Decision proposed |
|---|---|---|
| 1 | The binding | A **binding is the workspace record itself**: a `workspace.Record` whose `Root` is `<clone_root>/<name>` and which carries a new `Project` name. No second store. It is admitted by `create_session`'s **templated-root step**, next to the configured templated roots; `Authorizer.Authorize` (host directories) never sees a bound root and **a bound root never opens a host directory** (section 2). |
| 2 | What can go wrong | A hostile name, a link in `clone_root`, a replaced or second binding, a project that is paused or gone: each is refused or inert, with a test (section 3). |
| 3 | Which template | The console owner names one. Chat names none: it gets `workspace.default_template` (new operator key, **unset by default**: Chat then opens only projects that are already bound). A non-`untrusted` template means the operator trusts that repository's build files (section 4). |
| 4 | The content | **Recommended (a):** the Bridge makes `git clone --no-hardlinks` of **its own clone** into `work/` **before the first start**, repoints `origin`, then `GrantTree`. (b), a clone inside the container, is not recommended now (section 5). |
| 5 | Chat | `create_session` takes `project` (a name) instead of `root`; the answer says the workspace, the branch **at creation**, and `created: true/false` (section 6). |
| 6 | Slices | WP1 (record and binding), WP2 (the seed), WP3 (Chat); each after the review of this record (section 8). |

## 1. What exists (read from `main`)

- **One workspace per root, by a fixed ID.** `workspaceEnsurer.WorkDir` (`cmd/cirak/workspaceensure.go`) takes a templated **configured** root and a subdirectory, finds the workspace in the provider's own list by `workspaceIDFor(bridge, root)` (a digest of the Bridge identity and the root path), creates it when absent (`Create`), starts it when stopped (`Start`), and returns `<state_dir>/<id>/work[/<subdir>]`. Its `roots` map is **fixed at construction** from the lifecycle file. Per-root locks make a second concurrent first create impossible.
- **`create_session` refuses a root that is not in the file** (`internal/mcp/create.go`, "root is not a configured lifecycle root"), refuses a templated root unless `c.ws` is set, and **only the Claude Code harness runs in a workspace** ("OpenCode does not run in a workspace yet", D95 item 3).
- **The project already exists on the host.** `onboard_repository` (ADR-033) clones into `projects.clone_root/<name>` with `projects.CloneArgv` (`protocol.allow=never`, only https, `core.hooksPath=/dev/null`, `core.fsmonitor=false`, `--template=`, `--no-tags`, `--single-branch`, no submodules) and a closed environment (`CloneEnv`: private `HOME`, no `GIT_*`, `GIT_LFS_SKIP_SMUDGE=1`); `projects.ValidName` is `^[a-z0-9][a-z0-9._-]{0,63}$`; `CheckCloneRoot` refuses a clone root that is a link, not owned by the service user, or group/other writable; the registry `Entry` holds `{name, remote, harnesses, trust_instructions, state}` and **no path**; `projects.clone_max_bytes` (default 2 GiB) bounds a clone; `projects.max_projects` (default 50) bounds the registry.
- **Nothing puts the repository into `work/`.** `workspace.Spec{ID, Root, Template}` has no content field; `docker.GrantTree` (`internal/workspace/docker/grant_linux.go`, #1771) exists and **has no caller**.
- **The record** (`internal/workspace/registry.go`): `ID, Template, Root, Worker, Status, CreatedAt, UpdatedAt, Receipt, Profile, ProfileVersion, ProfileFiles`; the quota (`ReasonQuota`) is enforced by the provider's `Create`.
- **The `untrusted` template** (`internal/workspace/profile.go`, `resolver.go`): every repository build file is ignored, and the provider refuses it together with a profile that has a secret (`ReasonProfileUntrusted`, D92 item 3).

## 2. The binding

**Definition.** A project is **bound** when a workspace record exists with `Project == <name>` and `Root == projects.Cloner.Dest(<name>)` (always `<clone_root>/<name>`, never a path from a request). The record gains, additively: `Project` (the name), `RootDev` and `RootIno` (the identity of the project directory when it was bound), `Seeded` (the section 5 marker) and `Branch` (the branch the seed checked out). The ID is `workspaceIDFor(bridge, Root)` as today, so **one project has one workspace**, a retry after a lost answer finds it, and two Bridge processes name the same one.

**Admission.** `create_session` accepts a root when it is (1) a configured templated root, as today, or (2) the `Root` of a record that is **live**: not `deleted` or `failed`, **and** the registry entry of `Project` exists with `State` `cloned` or `session_ready` (not `cloning`, `clone_failed`, `paused`, `registered`) and its `remote` still passes `projects.remote_allow`. A project that fails (2) is **inert**: refused with a closed word, the record stays until its workspace is deleted. The decision is taken from the provider's list at call time, never from a cache (the same rule as `WorkDir`'s lookup).

**The path is never opened as a session directory.** A bound root maps to a workspace and nothing else: `create_session` on it calls `WorkDir` and **never** `Authorizer.Authorize` on the host path, so the binding cannot make OpenCode or Claude run in the Bridge's own clone. A test pins that no code path from a bound root reaches `Authorize`, `os.Chdir`-like use of the host path, or a native directory call with it.

**Modes and caps.** A binding grants `create` and `archive` and **never `delete` or `onboard`** (D65 and ADR-033 keep those in the operator's file). Its caps are the defaults of `lifecycle` (`DefaultMaxSessions`, `DefaultCreatePerHour`, `DefaultMaxTotalSession`); there is no per-binding setting. The number of bindings is bounded by the provider's quota and by `projects.max_projects`; nothing new is added.

**Removal.** A binding lives **exactly as long as its workspace record**: `Provider.Delete` removes both, and nobody else does; Chat has no delete (A6 section 4). Deleting a workspace **never touches** `<clone_root>/<name>`.

**Where the root identity is checked.** At bind time and at every admission the Bridge runs `CheckCloneRoot(clone_root)`, opens `<name>` through an `os.Root` of `clone_root`, requires a real directory (not a link) owned by the service user, and compares `(dev, ino)` with `RootDev` and `RootIno`. A project directory that was deleted and cloned again, or replaced by a link, is a different identity: `root_replaced` (the word `lifecycle` already has), **inert**, not rebound silently. Rebinding is delete the workspace, bind again.

## 3. What a hostile input or a second binding can do

| Input | What happens | Test |
|---|---|---|
| a project name that is not `ValidName` (`..`, `a/b`, upper case, a NUL, 65 characters) | `INVALID_INPUT` before the registry is read; the name is never joined into a path before it passes | table of hostile names, including every name `ValidName` refuses |
| a name that is valid but not in the registry | `NOT_FOUND`; no path is built | a name not onboarded |
| `<clone_root>` or `<clone_root>/<name>` is a link, or becomes one after the bind | `CheckCloneRoot` or the `os.Root` open refuses; the binding is inert | link swapped in between check and open (a seam, as `makeSubdir`'s) |
| the project directory is deleted and cloned again | identity differs, `root_replaced`, inert | replace after bind |
| a second bind of the same project with **another template** | the fixed ID finds the record; `have.Template != tpl` is `ReasonSpecConflict` (as `WorkDir` does today), **the template is never changed** | same project, two templates |
| two names for one remote | two directories, two workspaces, two quota slots | counts |
| the project is `paused`, `cloning` or removed from the registry after the bind | inert | each state |
| a hostile `.git` in the project (the repository is hostile) | the Bridge reads the project through `CloneArgv`'s own hardening only; the seed refuses a source with `objects/info/alternates`, a `.git` that is a file, or a shallow file (section 5) | each refused |
| a stolen console login or a prompt-injected Chat | can bind projects **already cloned** up to the quota, with the template of section 4, and can never choose a path, a URL or a template Chat may not name | quota test; the schema has no path or URL field |

**Residual (stated, not closed).** A stolen console login can create workspaces for every cloned project until the quota, and start containers (A6 section 10). A Chat that follows an injected prompt can do the same **only if the operator set `workspace.default_template`** (section 4), and each bind writes one `workspace_bind` audit line (project, template, `console` or `chat`; no path, no value).

## 4. Which template a project gets

- **The console** (TF1e, not in this task): the owner chooses from `workspace.templates_file`; the gate enforces the `untrusted` rule and the provider enforces it again.
- **Chat names no template.** `create_session{project}` uses the operator key **`workspace.default_template`** (new, optional, **unset by default**). Unset: Chat can open only a project that is **already bound** and answers `workspace_not_bound` otherwise (with the sentence that tells the person to bind it in the console). Set: it must name a template of the file; the key is validated at start like the other workspace keys.
- **What a non-`untrusted` template means.** The resolver reads the **project's** `devcontainer.json`, Dockerfile, features and lifecycle hooks from the clone and builds an image from them on the rootless daemon, and `postCreateCommand` runs inside the workspace. **Naming such a template for a project is the operator's trust statement about that repository's build files** (the same statement `projects.trust_project_config` makes about its OpenCode configuration). Because `workspace.default_template` applies to **every** project a Chat can name, the record recommends the operator set it to `untrusted` (build files ignored, secrets refused) and use the console to give a project a richer template. This is **DESIGN-QUESTION WP-DQ-1**.
- **The `untrusted` template and a profile with secrets.** Refused by the provider (`ReasonProfileUntrusted`) at create and again at every restart that renders the profile (A2); nothing here changes it. A project bound with `untrusted` and a profile that has no secret is the safe default for an unknown repository; its limitation is that the agent has no GitHub login in it, so it cannot push (section 5).

## 5. The content: how the repository gets into `work/`

**Common facts.** The workspace is created and then started by `WorkDir`; `Create` does not start the container (the code starts it afterwards when the status is not running), so the **first start is after the seed** and the container has never run when the seed writes. `work/` is a bind of the host directory `<state_dir>/<id>/work`; the container user is a mapped uid that reaches the Bridge's files only through the ACL entries `GrantTree` writes (#1771). The Bridge's own clone was made with `--single-branch --no-tags`, without submodules, and with LFS smudge off.

### (a) The Bridge copies its own clone: `git clone --no-hardlinks`

Run by the Bridge, on the host, in the closed environment of `CloneEnv`, with the hardening of `CloneArgv` and the one change a local source needs:

`git -c protocol.allow=never -c protocol.file.allow=always -c core.hooksPath=/dev/null -c core.fsmonitor=false -c credential.helper= -c transfer.fsckObjects=true clone --no-hardlinks --template= --no-tags --single-branch -- <clone_root>/<name> <state_dir>/<id>/work`

then `git remote set-url origin <the registry remote's https URL>` and `GrantTree(work, bridgeUID, containerUID, max)`.

- **Why `--no-hardlinks` is required, not an optimization.** A hardlink shares the inode: the ACL entries `GrantTree` adds for the container user would land on the **Bridge's own clone** and let the container write its objects. A copy cannot.
- **Private repositories and the token.** Nothing leaves the host: no network, no token in the container for the clone. A private repository the Bridge could clone is copied the same way.
- **Origin and a push.** A local clone's `origin` is the host path, which means nothing inside the container; the Bridge sets it to the **https URL built from the registry's `remote`** (`Remote.URL()`, never from a request). A push then needs only what a push needs anywhere: the profile's GitHub login (A2 and A4) and the egress allow list; a workspace with the `untrusted` template and no secret cannot push, **and says so** (section 6).
- **Hooks and `core.fsmonitor`.** A clone copies no hook and no `.git/config`: the new `.git` has what git wrote (`--template=` is empty). A hostile repository cannot set `core.fsmonitor` or a hook through its tracked files. **The risk is afterwards:** the container user owns write access to `work/.git`, so it can plant any of them; therefore **the Bridge runs git in `work/` exactly once (the seed), and never again** with its own identity unless through `CloneArgv`'s `-c` hardening and `CloneEnv`; the delete check (A6 3.4) already runs git by absolute path with `core.fsmonitor=false`, `core.hooksPath=/dev/null` and a closed environment.
- **Source preflight (refusals).** `<name>/.git` is a real directory (not a file, not a link); no `objects/info/alternates`; no `shallow`; the tree measured by a bounded walk is within `projects.clone_max_bytes` (the bound the clone itself had; **no new key**); the project's state is `cloned` or `session_ready`.
- **Atomic enough.** The step order is `Create`, **seed**, `Start`. A marker under `<state_dir>/<id>/seed` (outside `work/`) holds `copying` before the clone and `done` after `GrantTree`; `Record.Seeded` is set only after `done`. A crash leaves `copying`: because the container has **never run** (the seed precedes the first start, which a test pins), `work/` holds only the Bridge's own bytes and the next call may remove it with an `os.Root` and seed again. A record with `Seeded` false is never started.
- **Submodules and LFS.** Not copied: submodule directories are empty and LFS files are pointers (the source has them so). The agent can run `git submodule update` and `git lfs pull` **inside the workspace** if the image has LFS and the egress allow list and the profile's login allow it; this record promises neither. The answer says `submodules: not populated` when the project has a `.gitmodules` (a bounded read of one file, advisory).
- **Disk.** One more copy of the project on the host, bounded by the same `clone_max_bytes`; a repository over the bound is refused `seed_too_large` with nothing written. The workspace's own disk accounting is **UNVERIFIED** (TF1f's walk is not built).
- **Staleness.** The seed is the Bridge's clone **as of onboarding**; the Bridge has no refresh. The agent can `git fetch` inside the workspace under the same conditions as a push. Stated, not solved.
- **Time.** The seed runs under the root's lock and the ensure's own timeout (2 minutes); a larger copy needs its own bound, **UNVERIFIED** how long a 2 GiB local copy takes (a live probe is listed in section 7).
- **Branches per session.** **One clone per workspace, at `/work` itself** (`git clone` into the empty `work/`): all sessions of the project share it and use `subdir`s as today; code-server opens `/work` and sees the repository. A branch per session is the agent's own `git switch`/`git worktree` inside the workspace; the Bridge manages none (a Bridge-run `git worktree add` would be a second git run in a tree the container controls).

### (b) A clone inside the container, through the egress proxy, with the profile's GitHub login

Considered and **not recommended now**:

- It needs the profile's GitHub login **in the container at create** and the allow list to reach `github.com` at that moment; a workspace without both cannot get its repository at all, and `untrusted` never has a secret.
- **The token's reach** is the account's, not the repository's, when the login is A4's "all my repositories" class; and a `/run/secrets/<name>` file is readable by every process of the container user, the editor's terminal included (ADR-038 A1 CS2): a clone needs nothing a host copy does not.
- It needs a **new exec verb** (`cirak-ws-run` or the agent) that runs git for the Bridge in a container the user controls, with a credential helper for `/run/secrets/...`; that is a new privileged surface to review, where (a) uses code that exists (`CloneArgv`, `CloneEnv`, `GrantTree`).
- Clone time and failures (rate limits, an offline allow list) block a workspace's creation.
- **Where it is better:** always current, no host copy, files owned by the container user from the start, submodules and LFS possible. These are reasons to **add (b) later as an update**, run by the agent inside the workspace on request, **not** reasons to make it the first fill.

**Recommendation (WP-DQ-2): (a), `git clone --no-hardlinks` by the Bridge, then `GrantTree`.** The maintainer chooses; the build waits for this record's review.

## 6. Chat (part 3)

- `create_session` gains `project` (a name from `list_catalog`'s new `projects` list: bound or bindable, with state words only) **instead of** `root`; giving both is `INVALID_INPUT`. It stays `harness: claudecode` only (D95 item 3).
- **The answer** gains `workspace: {id, state, reason, created, seeded, branch, can_push}`: `created` is true when this call made the workspace and false when it was there; `branch` is the one the seed recorded **at creation** (a plain name read from the Bridge's own clone before the copy, never from the container's `.git`); `can_push` is false when the profile has no GitHub login or the template is `untrusted`, and the person is told in one sentence.
- Idempotency is the existing key: a replay returns the recorded outcome and never makes a second workspace (the fixed ID).
- **No new free field.** `project` is validated by `ValidName` and looked up in the registry; no path, URL, template, profile or branch is accepted. A test pins that the tool schema has none of them, and none of `delete`, `public`, `secret`, `profile`.
- The console's create form (TF1e) calls the same Bridge function with a template; it is out of this task.

## 7. Threat rows and live probes

Added to ADR-038 10.2 and 10.5 and ADR-022 section 8 (numbering not repeated):

- **A binding widens what Chat can open.** Mitigation: sections 2 to 4 (a live record, a live registry entry, a root identity, no host session, a closed template rule, the quota, the audit line). Residual stated in section 3.
- **The seed writes a hostile repository into a directory the container controls.** Mitigation: the container has never run; the Bridge runs git there once with the closed hardening and never again; `GrantTree` is fd-based and refuses a swapped entry (#1771). Residual: the agent's own git runs are the workspace's own risk.
- **A hardlink or a shared object store lets the container write the Bridge's clone.** Mitigation: `--no-hardlinks`, no `alternates`, source preflight, a test that no file of `work/` shares an inode with the source.
- **Disk exhaustion by many seeds.** Mitigation: `clone_max_bytes` per seed, the quota, `max_projects`; the host disk figure is the operator's. Residual: no per-workspace disk limit is known (**UNVERIFIED**).

**Live probes** (to add to the A1 live check, not edited here): a 2 GiB local `--no-hardlinks` clone's time and disk; that a container user reads and writes the seeded tree after `GrantTree` and cannot reach the source; a push from the seeded clone with a profile login; the first start after a crash at `copying`.

## 8. Slices

| Slice | Content | Tests | Does not ship |
|---|---|---|---|
| **WP1** | the record fields, the binding lookup and admission (section 2), `workspace.default_template`, the audit line, **no seed yet** | every row of section 3; a bound root never reaches `Authorize`; the template of a second bind never changes | the seed; Chat's `project` |
| **WP2** | the seed (section 5 (a)): the preflight, the clone, `origin`, `GrantTree`, the marker, the order `Create`, seed, `Start`, `seed_too_large` | a fake git and a fake tree: hostile source (alternates, `.git` file, shallow, link) refused; no shared inode; a crash at `copying` re-seeds; the container never started before `Seeded`; git is run once; mutants on each | (b) |
| **WP3** | Chat: `project`, `list_catalog`'s `projects`, the answer's `workspace` object, `can_push` | schema pin (no path, URL, template, delete, public, secret, profile); replay; `workspace_not_bound`; `INVALID_INPUT` for both fields | the console form |

Each slice has two security reviews (A and B) before it merges.

## 9. What changes in ADR-038 A6 if this is accepted

- **3.2 (a)** says "`create_session`'s **authorizer** admits a root that a record names". It is the **templated-root step of `create_session`** (and the provider's lookup) that admits it; `Authorizer.Authorize` is unchanged and never sees a bound root. A6 3.2 and its threat row are corrected to this wording.
- **4.1** says a repository without a workspace needs the console's create "or `onboard_repository` plus a default template (`workspace.default_template`, proposed, not decided)": this record **decides the shape** (unset by default, `untrusted` recommended), pending WP-DQ-1.
- **TF1e** needs WP1 and WP2 first, not only this record.

## 10. DESIGN-QUESTIONs

1. **WP-DQ-1: may Chat bind a project at all, and with which template?** (a) **No**: only the console binds; Chat opens bound projects. (b) **Yes, with `workspace.default_template` unset by default** and a recommended value of `untrusted` (this record). (c) Yes, with the template chosen per call by Chat: **refused** (A6 section 4: a template is not Chat's). **Recommendation: (b).** It is D114's goal ("Chat and console, no file edit"), the operator opts in with one key, and the default for an unknown repository is the template that ignores its build files.
2. **WP-DQ-2: how does the repository get into `work/`?** (a) the Bridge's `git clone --no-hardlinks` and `GrantTree` (section 5); (b) a clone in the container. **Recommendation: (a)**, and (b) later as an agent-run update.
3. **WP-DQ-3: is the seed's staleness acceptable?** The workspace starts from the Bridge's clone as of onboarding; the Bridge has no `git fetch` of its own. (a) accept, the agent fetches inside the workspace when it can push; (b) add a Bridge-side refresh to ADR-033 before each seed. **Recommendation: (a)**; (b) is a change to the onboarding record.

## 11. Facts and their sources

`cmd/cirak/workspaceensure.go` (`workspaceEnsurer.WorkDir`, `workspaceIDFor`, `roots`, the locks, `makeSubdir`); `internal/mcp/create.go` (`createCall`, `WorkspaceSessions`, the templated-root refusals, the Claude-only rule); `internal/lifecycle/authz.go` and `config.go` (`Authorize`, modes, caps, `Root.Template`); `internal/projects/clone.go` (`CloneArgv`, `CloneEnv`, `Cloner.Dest`, `Preflight`), `projects.go` (`ValidName`, the bounds), `registry.go` (`Entry`), `credential.go` (`CheckCloneRoot`); `internal/workspace/registry.go` (`Record`), `profile.go` and `resolver.go` (the `untrusted` rule); `internal/workspace/docker/grant_linux.go` (`GrantTree`, no caller); ADR-033, ADR-038 A1 (CS2 secrets text), A2, A4, A6 (3.2, 4.1, 10).

**UNVERIFIED, all of them:** that `Create` leaves the container stopped on a real daemon (read from the ensurer's own call order, not run); the time and disk of a large local copy; that `GrantTree` completes inside the ensure's timeout for a repository of the size limit; that a container user can use the seeded tree; the push from the seeded clone; no per-workspace disk limit; the exact `git` version's treatment of `protocol.file.allow` for a top-level local clone.
