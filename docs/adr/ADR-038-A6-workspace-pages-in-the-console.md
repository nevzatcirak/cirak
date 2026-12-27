# ADR-038 Amendment A6: workspace pages in the console (TF1)

Date: 2026-12-24. Status: **PROPOSED** (task #1736; reviewed in #1747, fixed in task #1753). **D112** (the planner's decision under the ADR delegation; the maintainer may change it, #117 comment 8037955439) records **DQ-2 = (b)** and **DQ-3 = (a)** below as **decided by D112**; **DQ-1 stays open with the maintainer** and TF1e waits for it. **Docs only:** this record writes no code, changes no default, no key, no workflow and no D-item. It designs the slice **TF1** that ADR-038 A2 section 3 names ("workspace pages and a create form on the console's write sockets, after W7") and the Chat half that goes with it. The host-per-workspace design for VS Code and opened ports is **PORTS-DESIGN** (task #1734, ADR-038 A5), which this record leaves its places for and does not decide.

**Evidence base.** Facts about Cirak are read from the code of `main` `be6f9ca` (2026-12-24) **and later** (the console connections script of section 1 and its D107 cap are in `main` `c3396f3`, 2026-12-24), cited by file. Nothing was run against a Docker daemon, a container, a live Bridge or a browser. A claim that no code in the repository shows is marked **UNVERIFIED** and has a "does not ship" outcome in section 8.

**The goal (the maintainer's).** Manage agents from Chat, need a terminal almost never, set things up once. Today the console shows **no workspace** at all.

## 0. Summary

| # | Topic | Design |
|---|---|---|
| 1 | Read pages | `GET /workspaces` (list) and `GET /workspaces/{id}` (one), server-rendered, **no script**, from the Bridge's records plus the provider's `Status` (section 2). |
| 2 | Write actions | start, stop, create, delete, wake as `POST` templates on a **new dedicated socket** `console.workspaces_socket` (D92 item 5: one socket per write surface), through the owner gate (section 3). |
| 3 | What exists | `Provider.Create/Start/Stop/Status/List` and the lifecycle `Manager` (start and stop) exist; **wake and delete are not wired** (the manager has no `Sessions` and no `Deleter`, D67 Q2); a console create has **no root** to create in (section 3.2). |
| 4 | Delete | typed confirmation; before the button the page names what is lost: **unpushed commits, uncommitted files, stashes** (section 3.4). Nothing exists today that reports unpushed commits: it needs a **new agent verb** and is slices of its own, and its list is **advisory** (reported by the workspace; the hard protection is the export's manifest and the provider's receipt checks). |
| 5 | Chat | `create_session` on a templated root already makes the workspace and the session; what is missing is a way to name a **repository** instead of a configured root (section 4). Delete, public ports and secrets stay out of MCP. |
| 6 | First use | one line per missing part, with the next step (section 5). |
| 7 | Script | **no new script for the read pages**; the write buttons need one small script of their own, and D94 has 34 bytes left: DQ-2, **decided by D112** as an own-cap script (section 7). |
| 8 | Slices | TF1a to TF1h, one day each; a/b/c parallel after one prerequisite (section 8). |

## 1. What exists (read from `main`)

- **Records.** `workspace.Record` (`internal/workspace/registry.go`): `ID`, `Template`, `Root`, `Worker`, `Status`, `CreatedAt`, `UpdatedAt`, `Receipt`, and from HP2 `Profile`, `ProfileVersion`, `ProfileFiles` (names, never a value). States: `creating`, `running`, `stopped`, `dormant`, `deleted`, `failed`, `unknown` (`internal/workspace/workspace.go`). The record has **no** repository, no last-use time other than `UpdatedAt`, no disk figure and no port.
- **Provider.** `Create` (idempotent by ID), `Start`, `Stop`, `Archive`, `Delete` (a receipt only), `Status` (reads the daemon, never a record), `List`, `OpenCode`, `ClaudeSpawner`. Refusals are **closed reasons** (`ReasonImage`, `ReasonAppsVolume`, `ReasonQuota`, `ReasonProfileMissing`, `ReasonSecretExpired`, `ReasonProfileUntrusted`, `ReasonDaemonSocket`, `ReasonOwnership`, `ReasonBusy`, `ReasonStashes`, ...; the list is `internal/workspace/workspace.go`), never a daemon's text.
- **Lifecycle (WIRE-1f, CONTRACTS.md "ADR-038 WIRE-1f").** One `wslife.Manager` runs `Tick` each minute: idle stop and, on a Claude run in a stopped workspace, `Prompt` (start, wait for health, then run). **Stays off (D67 Q2):** no `Source`, no `Sessions`, no `Deleter`. So `Manager.Wake` (`internal/workspace/wslife/manager.go`) answers `invalid_spec` (it needs `Sessions`) and `Manager.Delete` answers `workspace_delete_off` (it needs a `Deleter`). `Manager.Candidates` reports what a delete would reach and deletes nothing.
- **Create today.** There is no console create. `create_session` (`internal/mcp/create.go`) on a **templated lifecycle root** calls `WorkspaceSessions.WorkDir`, which makes **the one workspace of that root** when it is not there and names the session directory in it (`<state_dir>/<id>/work[/<subdir>]`). A templated root is a line of the lifecycle file (`internal/lifecycle/config.go`, `Root.Template`), a **host configuration file the console never writes**. `onboard_repository` (ADR-033 S2) clones into `projects.clone_root` and has no template.
- **Console.** The Sessions, Agents, Profiles, Extensions, Connections and transcript pages exist (`internal/dashboard/`); the gate allows `GET` on a closed list of templates and `POST` on a closed list of write templates, each family on **its own socket** (`console.projects_socket`, `extensions_socket`, `workers_socket`, `profiles_socket`; `docs/deploy/CONSOLE.md`). Every write passes the owner gate: Host, secret, identity pair, exact `Origin`, `X-Cirak-Console-Action: 1`, `Sec-Fetch-Site`, no query, `application/json`, a bounded body; the answer is rebuilt from closed fields; the audit line holds no value (ADR-031 amendments S5, HP1, HP4, CN1).
- **Sizes.** The scripts counted by D94 are 40 926 of 40 960 bytes; `dashboard-connections.js` has its **own** 4 096-byte cap (D107) and is not in the sum. **34 bytes** are free.

## 2. List and page of a workspace

Both are server-rendered `html/template` pages like the profile pages, behind the same login, with the page chrome and the phone-first single column of the session pages. **No script is needed to read them.** They appear in the shell menu only when `workspace.provider` is `docker` (otherwise the menu has no entry and the route answers `404`, as `/profiles` does without its socket).

**The list** (`/workspaces`): one card per record, newest use first. Each card, in words and not colour alone:

| Line | Source | Words (examples) |
|---|---|---|
| Name | the record: the repository's last path element of `Root`; the ID in small type | `acme-api` · `ws_ab...` |
| State | `Provider.Status` (the daemon), compared with the record | `Running`, `Stopped (idle)`, `Dormant`, `Failed: the image is missing`, `Not found in the daemon` |
| Template | `Record.Template` | `standard` |
| Last use | `Record.UpdatedAt` for a start or stop; the newest session activity for "last used" (both from the Bridge's own evidence, `wslife.Activity.LastActive`) | `Used 3 h ago` |
| Sessions | the session store: the count under this workspace's `work` directory | `2 sessions, 1 running` |
| Stale | `Record.ProfileVersion` against the profile's current version (A2 2.4) | `The profile changed after this workspace started. Restart it to apply.` |

**The page** (`/workspaces/{id}`) adds, in this order:

1. **State and the next step.** One sentence. A refused start shows the **closed reason in plain words and the step** (table in 5.2), never a daemon text.
2. **Repository and template.** Repository: the `Root` and, when ADR-033 knows it, the project name and remote (a name and a URL are not secrets). Template with its `description_for_chat`.
3. **Disk.** `work`, `claude` and state directories against the template's `disk_gib` (A2 section 4). **UNVERIFIED:** whether the rootless daemon reports per-container size cheaply; the page reads the **state directory** (a bounded `du`-style walk with a time limit, cached for 60 s) and shows `not measured` when it cannot, never a guess.
4. **Sessions.** The workspace's sessions as links to the existing session pages (a link, not a copy; the harness runs are the transcript strip of ADR-041).
5. **Places, not designs:** **Open ports** (a heading and the sentence `Not available yet`) and **VS Code** (a link slot). Their design is **PORTS-DESIGN** (A5); this record fixes only that each is **one named slot** in the template, so A5 fills it without changing this page's layout.
6. **Profile.** Its name and version, `stale` marker, the **names** of the files bound under `/run/secrets` (`Record.ProfileFiles`), never a value; a link to the profile page.
7. **Actions** (section 3), shown **disabled with the reason** when the write socket is off, as the profile forms are (`same_user`, `owner_unknown`, `path`).

**Redaction.** The pages show names, states and counts. No path outside the workspace's own `Root`, no container ID, no daemon text, no mount source, no environment, no label. A test pins a canary in each of those fields and finds it nowhere in a page.

## 3. Actions

### 3.1 The call each action needs

| Action | Manager or provider call | Wired in the running Bridge today? | What TF1 adds |
|---|---|---|---|
| **Start** | `Controls.Start`, through `Manager` (counted by `workspace_start_per_hour`, must pass Health within 60 s) | **Yes**, but only on a Claude prompt (`Manager.Prompt`); there is no explicit start | an exported `Manager.StartNow` (same cap, same health, same audit line) |
| **Stop** | `Controls.Stop` | **Yes** for the idle stop; no explicit stop | `Manager.StopNow`, **refused while a run, a guard or an attached human holds the workspace** (the same evidence as the idle stop; reason `workspace_busy`) |
| **Create** | `Provider.Create(Spec{ID, Root, Template, Worker})` | **Partly:** through `WorkDir` for a templated root | section 3.2 |
| **Wake** (a dormant one) | `Manager.Wake` | **No** (needs `Sessions`; dormancy itself is off, D67 Q2) | none in TF1: **no workspace is dormant while D67 Q2 is off**, so the button is not shown. It is specified here so that the day dormancy is turned on the page needs no redesign |
| **Delete** | `Manager.Delete` -> `Provider.Delete` (a receipt, a re-verified export, no stash, all sessions archived, no run) | **No** (no `Deleter`; off by default, D67 Q2) | section 3.4: the button is **absent** until the operator turns delete on; the page then shows what blocks it from `Candidates`' reasons |

Every action returns the closed word of `workspace.Error.Reason`; the page maps it to a sentence (5.2). Each writes **one `workspace_transition` audit line** (the manager's existing intent and result lines) **plus** the console's own `workspace_action` line with the operator login and the template, never a path or a value.

### 3.2 Create (repository, template, profile)

The form: **Repository** (a name from the list of projects the Bridge already knows, ADR-033 `list_projects`; never a free path or URL), **Template** (a name from `workspace.templates_file`, with its description), **Profile** (the template's own, or another from `list_catalog`'s list; an `untrusted` template offers only a profile with no secret, D92 item 3, enforced again at create).

**The gap.** A workspace is made *for a lifecycle root*, and a templated root is a line of a configuration file that the console never writes (D91's rule for the live configuration). So a console create **cannot** conjure a root. Three ways, with the one recommended:

- **(a) The console creates a workspace for a project the Bridge already cloned, and stores the binding in the Bridge's own state** (a `workspaces.json` record whose `Root` is `<clone_root>/<name>` and whose template is the chosen one), and `create_session`'s authorizer admits a root that **a record names**, in addition to the configured roots. No configuration file is written. This needs an amendment to ADR-022's authorizer (a root from state, not only from the file) and a review, and it changes the meaning of "the one workspace of a templated root". **A binding lives exactly as long as its workspace record:** it is removed by `Provider.Delete` of that workspace (the console owner's typed delete, 3.4, or the manager's timed delete if the operator turned it on) and by nobody else; Chat cannot remove or change one. **Until then a stolen console login that made a binding widens what Chat may open** (the bound root and its template, nothing else), which is why the console create is behind the owner gate and the quota, and why the threat row of section 10 says so.
- **(b) The console creates only for a templated root the operator already configured.** The form's repository list is the configured templated roots. No authorizer change; but each new repository still needs the operator to edit the lifecycle file by hand, which **breaks the goal** (set up once).
- **(c) The console writes the lifecycle file.** Refused: the live configuration is the operator's (D91), and a write surface that changes what Chat may create is the largest one the console could have.

**The rules of the binding, the content step and the Chat input are in [ADR-022 A1](ADR-022-A1-workspaces-for-cloned-projects.md) (task #1796, D114), which also corrects the wording "the authorizer admits": it is the templated-root step of `create_session`.**

**Recommendation (DESIGN-QUESTION 1): (a)**, with the recorded binding limited to a project under `projects.clone_root` and a template of the file, and the number of such workspaces bounded by the existing `workspace_quota` and `projects.max_projects`.

### 3.3 Typed confirmation, in general

A destructive action (**delete**; and a stop of a workspace with a run only if DQ-3 were answered (b), which D112 decided against: such a stop is refused with `workspace_busy`) shows the **consequence before the button** and requires typing the workspace's name. The typed text travels in the body and the **gate** compares it with the name it re-reads: a page cannot skip it. Start and stop of an idle workspace need no typing.

### 3.4 Delete: what is lost, named before the button

The page lists: (1) **commits not pushed** (a branch ahead of its upstream, or no upstream), (2) **uncommitted files** (a count), (3) **stashes** (the export already says `Stashes`; `Provider.Delete` refuses them: `ReasonStashes`), (4) sessions not archived, (5) the profile files bound (they go with it), (6) the disk freed. Items 4 to 6 come from the Bridge's own records; **items 1 and 2 are reported by the workspace** and are labelled so on the page (`reported by the workspace`).

**Nothing in `main` reports 1 or 2:** the export manifest holds stashes, hashes, sizes and modes, not the state of the working tree. **And the existing agent cannot be asked.** AG1 as built answers one question only, `holders <dir> <nonce>` (`internal/workspace/docker/agent.go`, `internal/workspace/wsagent`). A git inspection is therefore **a new agent verb**: code in `cirak-ws-agent`, a new bounded answer type (closed counts, a length bound, a nonce as `holders` has), the provider's side that sends it and checks the answer, and tests for each. It is **not** "the existing exec path", and TF1f below is sized as that work **alone** (the page and the wiring are TF1h).

**The answer is the workspace's own claim and can understate.** A Claude run, or a repository, controls `.git/config` (`core.fsmonitor`, hooks, aliases), `PATH` and the files themselves, so a hostile or merely odd workspace can report fewer commits or files than it holds. This record therefore states: **the list is advisory.** Mitigations for the verb: git is run **by absolute path**, with `-c core.fsmonitor=false -c core.hooksPath=/dev/null`, `--no-optional-locks`, a **closed environment** (no `PATH` search, no `GIT_*` from the workspace, a fixed `HOME`), and a time and output bound; the three commands are `git rev-list --count @{u}..HEAD`, `git status --porcelain` and `git stash list`. **None of that makes the list true;** it only removes the easy ways to make it false. **The hard protection is not this list:** it is the export's manifest (hashes, sizes, modes, owner, stashes) that `Provider.Delete` re-verifies, the provider's receipt checks, the archived-sessions rule and the busy refusal, which the workspace cannot talk its way past. The typed confirmation therefore says what the workspace reported and that the Bridge cannot confirm it.

**UNVERIFIED:** the verb has not been run in a container. If the workspace is stopped it needs a start, so the page says `start it to check` instead of guessing, and the button stays **disabled** until a check has answered. A check that cannot answer is `unknown`, and `unknown` blocks (it blocks the *absence* of an answer; it cannot detect a false one, which is why the list is advisory).

## 4. Chat

**Already works (D95 item 1, WIRE-1e).** `create_session` on a root with a template makes the one workspace of that root when it is missing, runs the session in it, and `send_prompt` restarts a stopped workspace through `Manager.Prompt`. `list_catalog` lists templates and profiles by name and description only.

**Missing for "open this repository and do X" with no console step:**
1. **A way to name a repository.** `create_session`'s input is a configured `root` (and a subdirectory). With 3.2 (a), the input gains **no new free field**: `root` is still chosen from the catalog, and the catalog's list now includes the project roots that have a template binding. A repository that has **no** workspace yet needs the console's create once (3.2), or the existing `onboard_repository` plus a default template (an operator key, `workspace.default_template`, **proposed, not decided**: the same choice as 3.2 (a), applied to a project that has none; DESIGN-QUESTION 1 covers it).
2. **A workspace state in the answer.** The result of `create_session` and `get_session` says `workspace: {state, reason}` using the closed words of section 5, so Chat can tell the person `the workspace could not start: the image is missing` and what to do, in the same words as the console.
3. **An explicit start and stop tool?** **No.** `send_prompt` already starts a stopped workspace; stopping is the idle rule's. A new tool would add a write surface for no case Chat needs.

**Stays out of MCP, by rule (and a test pins that no tool schema has the field):**
- **Delete.** Irreversible, and it needs a typed confirmation that only a page shows.
- **Public ports** (A5): Chat can never make a port public (the maintainer's rule, PORTS-DESIGN). A **private** port is A5's decision.
- **Secrets and profile bodies** (A2 2.5): no tool takes or returns a value.
- **Changing a template or a profile, creating a workspace with a profile other than the template's**, and **the `untrusted` rule**: not Chat's.

## 5. First use and a missing part

### 5.1 When nothing exists yet

If container mode is on (`workspace.provider docker`) and no record exists, `/workspaces` shows **one panel** instead of an empty list:

> **No workspace yet.** A workspace is a container where an agent works on one repository. **Create one** (button), or ask Chat to open a repository.

with the create form below it. The panel **replaces** the list; it shows no other card.

### 5.2 A part is missing: one line each, with what to do

The closed reasons of the provider, in the words the page and Chat both use. Each line is `what happened` + `what to do` (and says who does it: **you** in the console, **the operator** in a terminal once).

| Reason | Words |
|---|---|
| `workspace_image` | The worker image is missing. The operator builds it once: `deploy/cirak-worker/README.md`. |
| `apps_volume` | The volume with Cirak's parts is missing or is not the pinned one. The operator runs `cirak workspace apps build` and pins it once. |
| `daemon_socket`, `daemon_not_rootless` | The container daemon is not the private one Cirak needs. The operator checks the deployment (`docs/runbooks/ADR-038-A1-docker-live-check.md`). |
| `profile_missing` | The profile this template names is gone. Open **Profiles** and make it, or pick another template. |
| `secret_expired`, `secret_missing` | A key of the profile is out of date or gone. Open the profile and set it again, then restart the workspace. |
| `profile_untrusted` | An untrusted template may not use a profile with a key. Pick a profile without one. |
| `profile_secrets`, `claude_auth_default` | Keys in workspaces are not switched on yet. The operator opens that once (`workspace.profile_secrets`). |
| `workspace_quota` | There is no room: the disk or the workspace count is at its limit. Delete a workspace you no longer need. |
| `workspace_busy` | An agent is still working in it. Wait, or stop the run first. |
| `workspace_ownership` | The folders of this workspace are not owned the way Cirak expects, so it was not started. The operator checks the state directory once (`docs/runbooks/ADR-038-A1-docker-live-check.md`). **A workspace made before CONTAINER-UID (#1763) shows this word too: delete it and create it again.** |
| `app_cannot_run` | A Cirak part does not run in this workspace's image, so it was not started. Pick a template with the standard worker image, or have the operator rebuild the image (`deploy/cirak-worker/README.md`). |
| `container_exited` | The workspace's container ended right after it started, so nothing was run by this start. Stop it and start it again once; if it ends again, the operator checks the worker image and the parts volume, and a workspace made before this release is deleted and made again, because its container cannot be changed (`docs/runbooks/ADR-038-W7-live-check.md` 3.1). |
| `wrapper_old` | The parts volume holds an older wrapper that cannot be the container's main process. The operator rebuilds the volume, pins it again and makes the workspace again (`docs/runbooks/ADR-038-A1-docker-live-check.md` 3.1). |
| `profile_invalid` | A setting of the profile is outside what a workspace accepts. Open the profile, fix the field named there, then start again. |
| `workspace_has_stashes`, `workspace_export_unverified`, `workspace_sessions_not_archived` | Delete is blocked and **why in one sentence each**. Nothing was removed. |
| the egress proxy not running | **UNVERIFIED which reason names it** (the proxy's own failure is not a closed `Reason*` today): TF1a adds one (`workspace_proxy`) with the line `The network proxy is not running. The operator restarts Cirak.` |
| a login missing (Claude, GitHub) | The profile page shows the Connect card (A4); the workspace page links to it. |

A word that the table does not know shows as **`The workspace could not start. Reason: <the closed word>`** and nothing else (never the daemon's text), and the TF1a test enumerates **the subset of `Reason*` constants that a start or a delete can answer**, listed in that test by name (the 18 rows above: the 15 of the first version plus `workspace_ownership`, `app_cannot_run` and `profile_invalid`), against this table. The other constants (for example `session_unknown`, `workspace_relay_busy`, `workspace_path`) are answers of other paths and show the generic line; a new reason that a start or delete can answer is added to the test's list **in the same change** or the test is the reminder.

## 6. Console rules this design keeps

ADR-031 invariants and the amendments of S5, HP1, HP4 and CN1 apply unchanged. In particular: **the owner gate** on every `POST`; **one write socket per area** (`console.workspaces_socket`, `0700` directory, `0600` socket, a refusal when the Bridge and the workers are the same user, as the profile socket); **CSRF** by the S5 header and `Origin`; **a bounded body** (4 KiB, and the typed confirmation inside it); **CSP** with no inline script or style and `form-action 'self'`; **the answer rebuilt from closed fields**; **an audit line for every outcome**, accepted or refused, with no value; **phone width first** (one column, tap targets of 44 px, the state in words); **the session pages' look** (the shell, the `card`, `label`, `pill` classes), no new visual language. A page that cannot write (no socket, same user) still **reads**.

**ADR-031 amendment (prepared here, applied with the slice):** the `GET` templates `/workspaces` and `/workspaces/{id}`; the `POST` templates `/workspaces`, `/workspaces/{id}/start`, `/workspaces/{id}/stop`, `/workspaces/{id}/delete` (and `/wake` when dormancy exists), all on `console.workspaces_socket`; `docs/deploy/CONSOLE.md` gains the key and the environment variable. **Two independent security reviews with mutants** (as D91 requires for a write surface).

## 7. Script size

D94 counts every script but `theme.js` and `dashboard-connections.js` (D107) against **40 960** bytes; **40 926** are used, **34** are free. A page script for create, start, stop and delete (JSON bodies, the custom header, the typed confirmation, the closed-word mapping, the result region) is **about 3 000 bytes** by the size of `dashboard-extensions.js` (2 628) and the profile script (8 116, which does more).

- **The read pages need none** (section 2). That is where most of the value is.
- **The write buttons cannot be plain HTML forms:** the gate requires a JSON body and `X-Cirak-Console-Action`, which a form cannot send. So **a script is needed for writes**.
- **Options:** (a) **raise the D94 sum** by 3 KiB, a D-item change, **not made here**; (b) **a script of its own with its own cap**, as D107 did for `dashboard-connections.js` (4 096 bytes, not in the sum), and a test that pins that cap; (c) **reuse `dashboard-profiles.js`** through data attributes: refused, because that file is at 8 116 bytes and a page that loads secret-form code to start a container loads more than it needs.
- **Recommendation (DESIGN-QUESTION 2): (b), decided by D112**, `dashboard-workspaces.js`, cap **4 096** bytes, **loaded only on the workspace pages and only when the write socket is on** (as the profile script is not loaded when the forms are disabled), so a read-only deployment loads no script on them, the sum is untouched and D94 stays "nearly used up" without being touched again.
- **Built so far:** `dashboard-workspaces.js` **exists** (WS-CLEAN-2, task #1956), 4 096-byte cap pinned (`maxWorkspacesBytes`), outside the D94 sum, for **one** button only: **Clear downloads** of a stopped workspace (ADR-038 A12 section 8). It is loaded only on the page of a stopped workspace when the write socket is on. Delete still has **no button** (TF1h).
- **Built: the Start, Stop and Stop anyway buttons (STOP-BTN, task #2123, rc.24).** A second script of its own, **`dashboard-wsactions.js`**, cap **4 096** bytes (`maxWorkspacesBytes`, pinned, outside the D94 sum), loaded **only** on a page that has a button: the page of one workspace and the list, when the workspaces socket is on (`WorkspacesModel.ActionsOn`, the same switch as Clear downloads). **Start** for a workspace the daemon says is stopped (not dormant); **Stop** for one it says runs or is preparing; both sentences of the answers are told in words (`workspace_host_full`, the start cap `workspace_quota`, `workspace_dormant`, `workspace_not_seeded`, `workspace_unavailable`). **Stop asks first** and says what is lost (`/tmp` and every process in it) and what is kept (files, sessions, downloads). A Stop refused as `workspace_busy` says who holds it: **a session is running** (the page knows how many) or **something that Cirak cannot tell from a person** (an attached terminal or editor, the main process an older release's agent counts, an exec list the daemon cannot give); only in the second case the hidden **Stop anyway** appears, and it asks **a second time** and sends `POST /workspaces/{id}/stop-anyway`, audited as its own action `stop_anyway` (reason `operator_stop_anyway`). The Bridge's `StopAnyway` **never stops a run of its own**: an execution running, submitting, waiting for approval or of unknown end, a held guard, or no evidence of them, is `workspace_in_use`. **The record follows the daemon:** a record that says `running` for a container the daemon says is stopped (by hand, a reboot, an OOM kill) is brought to `stopped` by `StopNow`, by every tick of the manager and, before a start is refused for `workspace.host_memory_mib`, by the provider, so that its memory no longer counts (audit reason `daemon_stopped`).

## 8. Slices (one day each)

The order is by dependency; **a, b and c are parallel after TF1a**; d needs c; e needs a and d; **f (the agent verb) is independent of the console and can run in parallel with all of them**; h needs c, d and f. **TF1a is gated by DQ-3:** `StopNow`'s refusal of a busy workspace is DQ-3 option (a), **decided by D112**; if the maintainer changes it, TF1a changes with it.

| Slice | Content | Tests | Does not ship |
|---|---|---|---|
| **TF1a** (prerequisite) | `workspace.Reason` for the proxy; `Manager.StartNow` and `StopNow` (cap, health, busy refusal, audit); a read model `workspace.View` (record + `Status` + sessions + stale) behind an interface; no console | fakes: busy refuses a stop, the start cap counts, every `Reason*` has a sentence (5.2) | nothing: no surface |
| **TF1b** | `GET /workspaces` and `/workspaces/{id}`, the template, the shell entry, the redaction, the first-use panel (5.1), the places for ports and VS Code | golden pages; a canary in every field is nowhere in a page; the 404 without `docker`; the page has **no `<script>`**; width at 360 px (`scripts/ui/*-check.js` style) | the disk figure waits for TF1f's walk; the page says `not measured` |
| **TF1c** | the gate templates, `console.workspaces_socket`, the handler on the socket, the owner gate, the same-user refusal, the audit line; the ADR-031 and `CONSOLE.md` amendment | a test pins that **no other** `POST` template exists; CSRF, `Origin`, body bound, unknown field; the audit holds no value | ships **with two security reviews**; without them TF1c does not ship |
| **TF1d** | the page script `dashboard-workspaces.js` (4 096 cap): start, stop, the typed confirmation, the closed-word sentences | script cap pinned; no inline script; the confirmation is re-checked at the gate (a body without it is refused); mutants on each | none |
| **TF1e** | create: the form, `Provider.Create` through the socket for a project and a template, the binding of 3.2 (a), the `untrusted` rule at the gate | an untrusted template with a secret profile is refused at the gate and again by the provider; a name outside the lists is refused; idempotent by ID | **needs DESIGN-QUESTION 1 answered** and the ADR-022 authorizer amendment; without them only 3.2 (b) can be built |
| **TF1f** | **the new agent verb** of 3.4: the verb in `cirak-ws-agent` with its bounded answer type, the provider's side, the hardened git run (absolute path, `-c core.fsmonitor=false -c core.hooksPath=/dev/null`, `--no-optional-locks`, closed environment); no console | a fake agent: an oversized, malformed, replayed or wrong-nonce answer is `unknown`; a workspace that sets `core.fsmonitor`, a hook and a `PATH` shim in a fake tree does not get them run; counts are closed | the verb is **UNVERIFIED** until run in a container (the W7 runbook gets the probe); it ships with its own review (a new thing the workspace answers) |
| **TF1h** | the delete page: the list of 3.4 with its `reported by the workspace` label, the `Deleter` wired, the typed confirmation, delete off by default; the disk walk | fake verb: `unknown` blocks, counts are named and labelled advisory, stashes refuse; `Candidates`' reasons shown | **delete stays off until the operator turns it on** (D67 Q2); needs TF1c, TF1d and TF1f |
| **TF1g** | Chat: the `workspace` word in the answers of `create_session` and `get_session`; the catalog's project roots (after TF1e) | no tool schema has delete, public, secret or profile-body; the answer holds only closed words | the project roots wait for TF1e |

**Live probes** (added to `docs/runbooks/ADR-038-A1-docker-live-check.md`, not edited here): the inspection's three commands in a throwaway workspace; the per-container size figure of the daemon; the time of `StartNow` on a cold image.

## 9. DESIGN-QUESTIONs

1. **Where does the root of a console-created workspace come from?** Options in 3.2. **Recommendation: (a)**, the binding is a Bridge-state record naming a project under `projects.clone_root` and a template, admitted by `create_session`'s authorizer next to the configured roots; no configuration file is written. Needs a reviewed ADR-022 authorizer amendment, and a binding is removed with its workspace by the owner's delete (3.2). **Still open with the maintainer; TF1e waits for it.** If the maintainer answers (b), TF1e shrinks to a pick-list of configured roots and "set up once" stays false for each new repository.
2. **How does the write script fit D94?** Options in section 7. **Recommendation: (b)**, its own 4 096-byte script, loaded only on the workspace pages and only when writes are on, as D107 did. **Decided by D112** (the planner, under the ADR delegation; the maintainer may change it). (a), a larger D94 sum, would be a D-item change and is not made.
3. **May the console stop a workspace that has a run in it?** **(a)** no: refuse with `workspace_busy` and the page says `Stop the run first` (the idle rule's own evidence); **(b)** yes, with the typed confirmation, which interrupts the runs (a run is lost; its transcript stays). **Recommendation: (a).** A stop that kills an agent's work is what the maintainer's goal of never needing a terminal should not make easy; interrupting a run already has its own, existing action. **Decided by D112** (the planner, under the ADR delegation; the maintainer may change it).

## 10. Threat rows

Added to ADR-038 10.2 and 10.5 (numbering not repeated).

- **A new write surface that can start containers and delete files.** Mitigation: its own socket, the owner gate, the same-user refusal, bounded closed bodies, the typed confirmation re-checked at the gate, an audit line for every outcome, **delete off by default**. **Residual:** a stolen console login can start and stop workspaces; it cannot delete unless the operator turned delete on, and cannot create outside the lists.
- **A page leaks a path, a mount source, a daemon text or a profile value.** Mitigation: the redaction test of section 2 with a canary in every field; closed reasons only.
- **A delete that loses work.** Mitigation: the typed confirmation names what the workspace **reported** (unpushed commits, dirty files, stashes), labelled advisory; `unknown` blocks the absence of an answer; **the hard protection is the export's manifest, the provider's receipt and archive checks and the busy refusal**, which the workspace cannot influence; delete is off until the operator turns it on. **Residual:** a hostile or odd workspace can understate its own list, so the list can say less than is lost; it is a help to a person, not a guarantee, and the page says so.
- **A create from the console widens what Chat can open.** Mitigation: a binding names a project under `projects.clone_root` and a template of the file only; the `untrusted` rule is enforced at the gate and the provider; the count is bounded by the quota. **Residual:** a stolen console login that made a binding widens what Chat may open until the binding is removed, which is with its workspace by the owner's delete (3.2).
- **A model deletes or exposes.** Mitigation: no MCP tool for delete, public ports, secrets or a profile body, pinned by a schema test.
- **A stale page acts on a changed workspace.** Mitigation: every action names the record's `UpdatedAt`; a mismatch answers `stale` and the page reloads (the profile form's `version` rule).

## 11. Facts and their sources

`internal/workspace/registry.go`, `workspace.go` (the record, the states, the closed reasons); `internal/workspace/wslife/manager.go`, `delete.go` (`Wake`, `Delete`, `Candidates`); `cmd/cirak/workspacelife.go` (the manager given no `Source`, `Sessions` or `Deleter`); `internal/mcp/create.go` (`WorkspaceSessions`, the templated root); `internal/lifecycle/config.go` (`Root.Template`); `internal/workspace/docker/delete.go` (the stash refusal); `docs/CONTRACTS.md` "ADR-038 WIRE-1f"; `docs/deploy/CONSOLE.md` (the sockets); ADR-031 amendments S5, HP1, HP4, CN1; ADR-038 A2 sections 2.4, 2.5, 3, 4, 5 and A4 (the Connect card); ADR-033 S2.

**UNVERIFIED, all of them:** the per-container size from the rootless daemon; the three inspection commands inside a workspace through the agent; the cost of `StartNow` on a cold image; that a state-directory walk is cheap at the quota's size; the pixel layout at 360 px (the golden pages and the width check are slice tests, not run here).

## 12. Consequences and limitations

- **Docs only.** No code, key or default changes; the host binary stays what ships until A2's gate.
- **The read pages are the cheap half and carry most of the value:** TF1b alone ends the "the console shows nothing" state without a write surface or a script.
- **Create and delete are the costly half:** a new socket, two reviews, an authorizer amendment (3.2 (a)) and an inspection nothing builds today. They are separate slices so the read half can ship first.
- **PORTS-DESIGN (A5) is not decided here;** the page has one slot for each of its parts, and if A5 chooses a different page structure the slots move, not the rest.
- **Nothing was run.** Every claim about the daemon, the exec path, the size walk and the width is UNVERIFIED with a slice that does not ship without it.

## As built: TF1b, the read pages (task #1795)

`GET /workspaces` and `GET /workspaces/{id}`, server-rendered, **read-only**: no form, no write control and no script of their own (the page loads only the shared `theme.js`; `dashboard-workspaces.js` does not exist yet, TF1d). They are `internal/dashboard/workspaces.go`; the source is the dashboard's `WorkspacesSource` (one method, pinned by a test), which `cmd/cirak/workspacepages.go` fills from TF1a's `workspace.Viewer` and **only with `workspace.provider docker`**: without it the source is nil, both routes answer `404` and the menu has no `Workspaces` entry. The console gate lists `/workspaces` (exact) and `/workspaces/` (prefix, only a workspace ID of the shape `ws_` and 26 characters of `a-z2-7`); **no `POST` template for workspaces exists**.
- **What a card says:** the name (the root's last element, re-checked by the page), the ID, the state **in words and a chip** (`Running`, `Stopped`, `Dormant`, `Creating`, `Failed`, `Deleted`, `Not found in the daemon`, `State not known`; the daemon's word wins over the record's, a disagreement is said and never guessed away), the last use (`Used 3 h ago`), the template, the session count (`2 sessions, 1 running`; `Sessions not known` while no session store is attached) and the stale-profile line of 2. The page adds the state and its next step, the template, `Disk: not measured` (TF1f's walk), the sessions, the two slots **Open ports** and **VS Code** (`Not available yet`, one named element each: `ws-ports`, `ws-vscode`), the profile (a link to its page, its version, the **names** of its bound files) and an Actions card that says start, stop and delete are not available from the console yet.
- **First use (5.1):** no record shows one panel, `No workspace yet.`, and no card; the create button is **not drawn** (no write surface), the sentence says to ask Chat.
- **Reasons (5.2):** `workspaceReasonSentences` has the 22 reasons a start or a delete can answer (11 of them are rows of the table in 5.2; the other eleven have their sentence in the code table only, `workspace_cache_full` of HOME-CACHE (ADR-038 A10) among them; `workspace_ownership` says "delete it and create it again", and `container_exited` says the same for a workspace made before IDLE-MAIN), each as what happened and what to do; the closed word is not shown where its sentence is; a well-formed word that is not in the table shows `The workspace could not start. Reason: <word>`; anything else `Reason not recorded.` (the page never echoes a daemon text). **The Bridge does not record why a start was refused**, so in production a failed workspace shows `Reason not recorded.` until something stores the last refusal: a DESIGN-QUESTION below.
- **Redaction:** the model has no path, container, mount, label or environment field; the page re-checks every string it prints (a name and a file name by a closed shape, a profile by the profile-name shape, a state by its closed set, a reason by the word shape), caps the rows (200) and the lengths, escapes everything, and an unreadable source is `503` with one fixed sentence. A test puts a canary (markup, a path, a daemon text, a token) in every field and finds it in no page.
- **Caps (measured):** D94's sum of scripts is **untouched** (no script was added: 40 926 of 40 960 bytes). D104's stylesheet: `dashboard.css` went from 32 071 to **32 402** bytes of 40 960. A page is about **2.2 KiB** (list of 3), **2.5 KiB** (one workspace), **1.4 KiB** (first use) and **59 KiB** for the 200-row bound.
- **Width:** one column, the session pages' `card`, `chip` and `label` classes, no fixed width, long names wrap; `scripts/ui/phone-check.js` now also visits `/workspaces`, a running and a failed workspace and checks 360 px besides 390 and 320, with the fixtures of `TestPhoneServe`. **The browser check was not run** here (it needs a headless Chromium); the structure is pinned by tests.
- **DESIGN-QUESTION TF1b-DQ-1:** record the last refusal's closed reason of a start (a field of `workspace.Record`, or a small store next to it, written by `Prompt`/`StartNow`) so that the page can say why a workspace did not start. Without it 5.2's table is complete and unused for `Failed`. **TF1b-DQ-2:** the session count needs a `wslife.SessionCounts` over the session store (not wired: the pages say `Sessions not known`), and the template's `description_for_chat` and the repository's remote need a read the view does not carry; both are one small read each, TF1b-follow-up.

## As built: TF1c, start and stop (task #1813)

The write path of the pages, **start and stop only**. `console.workspaces_socket` (key, `CIRAK_CONSOLE_WORKSPACES_SOCKET`, schema entry, absolute and clean, distinct from the five other sockets) turns on two `POST` templates in the gate, `/workspaces/{id}/start` and `/workspaces/{id}/stop`, and the Bridge's handler on the same socket (`cmd/cirak/workspacessocket.go`). **No script** is added (TF1d is the page script; D94's sum and the 4 096 cap are untouched), **no create, no delete and no wake** template exists (a test pins that the only paths that reach the socket are the two), and the read pages need no socket.
- **Gate (`internal/console/write.go`).** The ID shape `ws_[a-z2-7]{26}` is the TF1b one; the body is exactly `{}`; the answer is rebuilt (`{}` or `error_code` and `reason` in their closed shapes); the audit line has the events `workspace_start` and `workspace_stop`, the workspace ID and the closed action; the gate's bound is 4 minutes. `console.Config.Validate` refuses the key when it is relative, unclean or the path of another socket.
- **Bridge (`cmd/cirak/workspacessocket.go`).** One route regex, `POST` only, the operator header in its shape, **the owner gate asked on every action** (ADR-040 3.1: same user and owner unknown refuse, as for the profiles socket), the body bounded and `{}`; then `Manager.StartNow` or `Manager.StopNow` (TF1a): the start cap, the health check and the busy refusal are the manager's, so the socket adds none of its own. The action runs on **a context of its own** (3 minutes, the manager's start bound): a gate that hangs up does not abort a start half way. A refusal is a closed word: `workspace_busy` and `workspace_dormant` answer 409, `workspace_unknown` 404, the start cap and an unavailable daemon 503; an error that is not a workspace error, a code outside the table or a reason of another shape is `workspace_unavailable`. The socket is opened only with a docker runtime and its lifecycle manager (otherwise `cirak config check` refuses the key), never in a read-only process, and never in a same-user deployment. The manager is given **no `Deleter`**, so no delete is reachable by any route here.
- **Audit.** The gate's line and the socket's `workspace_action` line (operator, workspace, template, action, outcome, reason) plus the manager's own transition lines; none holds a path or a value.
- **Claude deny list.** The socket's directory is in the deny list of a single_user Claude worker (the same rule as the other write sockets): a worker with the Bridge's uid could otherwise start and stop containers.
- **DESIGN-QUESTION TF1c-DQ-1 (the stale rule).** Section 10 says every action names the record's `UpdatedAt` and a mismatch answers `stale`. The read model has no `UpdatedAt` and the page does not carry one, so the body stays `{}` in this slice. Start and stop are idempotent on the state asked for (a running workspace is not started again; a stopped one is not stopped again) and a stop that meets a run is refused as busy by the manager's own evidence, so a stale page cannot do more than the state it asks for. Adding `updated_at` to the view, the page and the body is a small change with TF1d (the script is what reads it); until then the stale rule is **not** built.
- **DESIGN-QUESTION TF1c-DQ-2 (a bound on concurrent actions).** The manager serialises one workspace and the start cap bounds starts per hour, but a stop and a start of different workspaces run side by side without a limit. One person is the only caller and the gate's failure budget bounds a stolen login's guesses, so none is added; a small semaphore on the socket is the cheap answer if the reviews ask.
- **The two security reviews** (B and E) are the condition of the merge; the mutants of this slice are listed in the report of task #1813.
- **Limitations.** Nothing was run against a real daemon, a real gate, a browser or a Bridge. The 4-minute and 3-minute bounds are the sizes of the manager's start path (UNVERIFIED on a cold image: the live probe of section 8 is the time of `StartNow`).

## 11. Why a workspace stays up (LIVE-23-D, task #2122, LIVE-6)

A container of an **earlier release** (its parts folder is not the configured one) was never stopped for idleness: its agent is that release's, and before HOTFIX-HOLDER (#1930) the agent's family was the whole `bin/` directory, so the container's own main process counted as an attached `claude`, for ever (33 h on a real host). **The Bridge no longer asks the agent of such a container** (`agentUntrusted`); the exec listing, an open editor, the Bridge's own runs and its guard still decide, so it is stopped after the idle time when the Bridge has no run, guard or exec there. A rc.23 workspace with a process left behind is stopped after 240 minutes of quiet (`LeftoverIdleMinutes`), and after a Bridge restart (which forgets the count) by the record's clock and the configured idle time. A workspace that is held and whose **record's clock** (`UpdatedAt`, which is not activity: it moves at a start, a stop or a settle) is older than its idle time writes **one** audit line `idle_hold` (refused) per reason: `held_guard`, `held_attached`, `held_attached_unsure`, `held_no_evidence`. A run (`held_run`) is activity and never idle, so it writes no line and ends what was said before (the same reason is said again when it returns); what was said is also forgotten when the workspace is seen not running. A Bridge with no evidence wired says `held_no_evidence` and does not read the evidence for the idle time. Residual (a question for the maintainer): the line cannot say that a held workspace had activity after the record's clock, because a held reason carries no `LastActive`. Limitation: the Bridge no longer sees a `claude` that a person started by hand in such an old container.
