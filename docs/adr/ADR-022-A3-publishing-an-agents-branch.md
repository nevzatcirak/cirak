# ADR-022 Amendment A3: the Bridge publishes an agent's branch, the credential never enters a container (PUSH-REC)

Date: 2026-12-27. Status: **PROPOSED** (task #2125; a record only: **no code, nothing built**). **Revised in FIX-2130 (task #2148)** after the two reviews (#2138, #2139) and D151, D152: the changes are marked "(FIX-2130)" in the text; the record stays PROPOSED and changes no D-item. It answers the gap the live test of rc.23 left: the loop closes up to a **local commit**
in the workspace, and nothing in the product can bring that commit to GitHub (`CanPush` is false in every answer: `cmd/cirak/workspaceensure.go`, "nothing reads a profile login yet: a seeded workspace
cannot push"). **D150** (the maintainer, 27 December, "Önerin ile devam edelim"): **Chat may publish an agent's branch and open its pull request without his approval for each one**, inside the bounds
this record proposes and he accepted: the GitHub credential never enters a container; the Bridge takes the branch out, checks it and pushes it itself; only names below `cirak/`; never `main` or
another branch, never with force. **The merge stays his in every case.** The question the task carried is therefore answered and is not reopened here. This record changes **no D-item**; it changes
ADR-022 A1 section 5 ("Origin and a push") only by adding a second way beside the one it describes. Facts are marked **VERIFIED** (read in the code or the record named, 2026-12-27, `main` `0db3eff2`)
or **UNVERIFIED** (from memory, from a vendor page not re-read here, or not tried). Nothing was run: no GitHub, no daemon, no container.

## 0. Summary

1. **The tool.** `publish_branch{project, workspace, agent?, pull_request?}` for Chat (and the same action for the console). The Bridge asks the workspace's own image, in a **helper container
   with no network and the work tree read-only**, for a **git bundle** of the one branch `cirak/<agent>` since a commit the Bridge's own clone knows (the method of the export of WS-DELETE-2). The
   Bridge checks the bundle **on its own side**, in its own clone, with a closed git environment, and pushes the result itself, with its own credential, to **`cirak/<workspace>/<agent>`** on the
   project's remote. It then, if asked, opens a pull request (draft by default) with a title and text from Chat. **The merge is never done by it.**
2. **The credential** is a **write credential of the Bridge**, separate from the clone's read-only one (ADR-033) and **separate from every profile login** (ADR-038 A2/A4: those are mounted into
   containers). It is read only by the push helper of the Bridge. **It never enters a container, a request, a log or an audit line.** First slice: a **fine-grained token in a `0600` file** the
   maintainer makes, scoped to the repositories he names (the shape of ADR-033 section 4, Phase 1); then a write-only form in the console; later a GitHub App token per push (section 3).
3. **What a push from inside the container would be, and why not.** Compared in section 2: a token in the container reads and writes **every repository the login reaches**, to any code the agent runs.
4. **The checks** (section 4): a bundle that is not exactly the one branch, whose prerequisites the Bridge's clone does not hold, that is over the bounds, whose objects fail `fsck`, that is not a
   descendant of the recorded base, that **changes `.github/` or `CODEOWNERS`** (D151: refused, said in a sentence), whose objects fail the **strict** check or inflate past a bound (FIX-2130), or whose target name is not the closed one, is refused with a closed word and **nothing
   is pushed**.
5. **The honest residual (section 6):** a pushed branch **runs the repository's CI** before anyone looks (a `push` or `pull_request` workflow of the **same** repository gets its secrets). The workflow-file D152 accepted it for now (PUB-DQ-1 (a)): publishing is switched on project by project, a repository whose CI holds secrets sets up an approval (an environment with required reviewers) first, and the console says so where the switch is.
   refusal does not cover what the workflows run (`Makefile`, test files, `package.json` scripts). This is the largest new risk of the record; the options are section 6 and **PUB-DQ-1**.
6. **Slices** (section 9), each with an estimate: PUB-1 the branch end to end (L), PUB-2 the pull request (M), PUB-3 the console form, the switches and the card (M), PUB-4 the upkeep of the published refs (S), PUB-5 a per-push
   App token or a fork (L, later, a decision). **PUB-1 is the first slice to build, not a release** (FIX-2130, P2-3 of #2139): D150 is "publish and open the pull request" (PUB-2) and D151 puts the credential form and the
   switches in the first release that can publish (PUB-3), so **the release is PUB-1 + PUB-2 + PUB-3**, about 8 to 9 working days with the review fixes (section 9).
7. **The same-user case (FIX-2130, P2-1 of #2139).** Where OpenCode or any shell-capable harness runs as the Bridge's own OS user, the write credential file is **readable by the agent**: "never enters a container" does not mean "the agent cannot get it". `publish.enabled` therefore refuses to turn on there unless the maintainer records the residual (section 2, `publish_credential_exposed`), and the right credential for that deployment is D, an App token of one hour and one repository. **DQ-PUB-9 is decided (D155, D156, PUB-3):** option 2 now, option 3 (the App token, PUB-5) later; section 10.
   App token or a fork (L, later, a decision).

## 1. What is true today (read off `main` `0db3eff2`)

| # | Fact | Status |
|---|---|---|
| F1 | A workspace's repository is the Bridge's own clone copied by `git clone --no-local --no-hardlinks --template= --no-tags --single-branch`, then `origin` set to the https URL built from the registry's `remote`; since A2 each agent has its own repository at `/work/<agent>` with the branch **`cirak/<agent>`** made by the Bridge (`git branch` + `git symbolic-ref`, no checkout). Layout 1 workspaces have one repository at `/work`. | **VERIFIED** (ADR-022 A1 section 5, A2 section 2) |
| F2 | The container's user can write `work/`, including `.git/config`, hooks, refs and objects. **Everything in a workspace's repository is the agent's, and so is hostile until proven otherwise.** The Bridge runs git in `work/` once (the seed) and never again with its own identity; a host git over a repository the container wrote is refused by design (ADR-038 6.3, ADR-023 F1). | **VERIFIED** (A1 section 5 "Hooks and `core.fsmonitor`"; A2) |
| F3 | The Bridge's clone has `origin` = the validated URL; `verifyClone` checks the destination, `.git` as a real directory, one `origin` URL and no executable hook, and **the seed's `checkSource`** (not `verifyClone`) is what refuses an alternate, `http-alternates`, a shallow file, `info/grafts`, a `commondir` and a link: **a publish reruns both on the Bridge's clone before it fetches** (FIX-2130, P3-1 of #2138); it is fetched into once per first seed (ADR-033 A1) with `fetch.fsckObjects`, a private `HOME`, `GIT_CONFIG_NOSYSTEM`, and the clone's credential helper scoped to `https://github.com/<org>/` with `credential.useHttpPath`. | **VERIFIED** (ADR-033 A1 sections 2 and 3) |
| F4 | The clone's credential is a fine-grained **read-only** PAT in a `0600` file read only by a helper git runs; ADR-033 section 4: "**this ADR grants no write credential**"; Phase 2 "together with the first write need (push, a pull request)": a **GitHub App** (1 h tokens). | **VERIFIED** (ADR-033 section 4) |
| F5 | The console's GitHub connection (ADR-038 A4 CN5, device flow) stores **one broad token** ("all my repositories", least privilege: no) as the profile secret `github_token`, which a workspace of that profile receives as the `gh` host file; `untrusted` templates may name no profile with a secret. | **VERIFIED** (A4 sections 3 and the card, A2 2.1 (c)) |
| F6 | WS-DELETE-2 (PR #2052, **not yet on `main` at this base**; it is the next to be merged) runs `cirak-ws-run export` in a short-lived **helper container** of the template's image, the workspace's uid, **no network**, root file system read-only, the work tree **read-only**, a scratch directory writable; git runs **there** with a closed environment (no hooks, no fsmonitor, no external diff or textconv, no global or system configuration, `safe.directory`), the configuration overrides that close every program the repository names (`GIT_CONFIG_COUNT`, with a canary for a git that ignores them), a bound on the bytes of the whole scratch directory and on the repositories (32); it writes `work.bundle` and the Bridge reads the files (no link followed, bounded). | **VERIFIED** (A14 slice 2 and the PR's code; the PR is not merged) |
| F7 | `CanPush` and `branch` are in the answer of `create_session{project}` (`internal/mcp/create.go`); `CanPush` is false because no login is read. A push from **inside** the container needs the profile's GitHub login, the egress allow list and an `origin` that A1 set to the https URL. | **VERIFIED** (`create.go:186`, `workspaceensure.go`) |
| F8 | The Bridge writes to a project through the console and Chat only by operator-granted words (`onboard`, ...): a Chat tool exists only for a principal whose file grants it. | **VERIFIED** (A1 section 6, ADR-033 section 2) |
| F9 | ADR-042 puts the machine's workspaces behind a closed set of provider calls and streams; the registry, the clones, the audit, the **secrets** and the scheduler stay on the server. | **VERIFIED** (ADR-042 section 1, F1, F3) |
| F10 | GitHub's own pages, read 27 December by review #2138: a `push` event "includes workflows that are not merged into the default branch" (**VERIFIED**; which commit's workflow *file* is used is not stated). "With the exception of `GITHUB_TOKEN`, secrets are not passed to the runner when a workflow is triggered from a forked repository", and an environment's secrets are available "only after any configured rules (for example, required reviewers) pass" (**VERIFIED**: the fork half and the reviewer mitigation). That a branch **of the same repository** gets the repository's secrets is the converse of those and is stated nowhere that was read (**UNVERIFIED**). The `workflow` OAuth scope / a fine-grained **Workflows** permission is needed to add or update workflow files (**VERIFIED**); the refusal text and whether GitHub looks at every commit of a push or at the net change are **not documented**. Rulesets and branch protection can restrict who pushes to matching branches (**VERIFIED**); a line that confines **one token** to `cirak/**` was **not found** (**UNVERIFIED**: the live check tries it). | **VERIFIED** and **UNVERIFIED** as marked (FIX-2130) |

## 2. Where the credential lives: four ways, compared

| Way | Reach of the credential | Who can read it | What an injected or hostile agent can do with it | Cost |
|---|---|---|---|---|
| **A. A push from inside the container** (a profile's login mounted, `git push` by the agent) | **every repository the login reaches** (the device-flow token is "all my repositories"; even a fine-grained one reaches every repository chosen when it was made, for as long as it lives) | **every process of the container user**: the agent, the editor's terminal, any dependency it installs | read and write **any branch of any of those repositories, `main` included**, change workflows, delete a branch, push force if the repository allows, send the token out through whatever the egress list allows (`github.com` is on it, and gists, issues and the API are `github.com` too) | none: it exists (`CanPush`), needs the egress list and the login |
| **B. A deploy key per repository** (SSH, write enabled) | exactly **one** repository | the container, if the key is mounted; or the Bridge, if it holds it | write to **every branch of that repository**, `main` unless protected; **cannot open a pull request** (no API); one key per repository, written and kept by hand | one key per project; SSH egress and host key pinning; no pull request |
| **C. A token the Bridge holds and pushes with itself** (this record) | the repositories the maintainer chose when he made it (fine-grained: `contents:write`, `pull_requests:write`; **never** `workflows`, `administration`, `secrets`) | **only the Bridge's push helper** (a `0600` file read through git's helper protocol, as ADR-033's) | **nothing**: it is not in a container. What the agent can do is limited to what the Bridge's code does with a bundle it checked: one closed branch name, never `main`, never force | the Bridge's own checks (section 4); one more secret on the Bridge's host; the same-user case below applies **if** OpenCode or any shell-capable harness runs as the Bridge's OS user: then the agent can read the file |
| **D. A GitHub App** (Phase 2 of ADR-033) | **one repository per token**, permissions narrowed per token, **1 hour** | the Bridge (the app's private key, `0600`) | as C, and the stolen token dies in an hour and names one repository | the Bridge signs a JWT and calls `api.github.com`; the maintainer registers an app (like the OAuth app of CN5); more code |

**Choice: C now, D later.** C is the smallest thing that keeps the credential out of the container: **the agent never holds, sees or can ask for it**, which A and B cannot say. The one thing C does not
solve is that a token with `contents:write` can write **any** branch the repository's rules allow: "never `main`, only `cirak/...`" is **the Bridge's code**, so the **second wall is the repository's own**
(a branch protection or ruleset on `main`, and on every branch that matters, which the maintainer sets once and the record asks for in the deployment step). D narrows the reach in time and to one repository
and is the right end state; it is a decision of its own (PUB-DQ-3), not a reason to wait.

**The same-user case (FIX-2130, P2-1 of #2139).** ADR-033 section 4 says it plainly for the clone's token: OpenCode's file tools run as the OpenCode user, and in the live deployment that is the same user as
Cirak, so **the agent's shell can read a `0600` file of its own user**; the only isolation is a separate OS user. `claudeDenyList` is a belt for Claude's own file tools only. For the clone's read-only token
that leaks a clone; for **this** token it would let the agent **push any unprotected branch, `main` included, of every repository the token names**, which is exactly "never `main` or another branch" of D150,
outside the Bridge's code. So, in the record: (a) where a shell-capable harness runs as the Bridge's user, the write credential is **readable by the agent**, and "the credential never enters a container"
is true and is **not** "the agent cannot get it"; (b) `publish.enabled` **refuses to turn on** with the closed word `publish_credential_exposed` ("the publish credential file is readable by a harness that
runs agents") and a `cirak doctor` line, **unless** the credential file belongs to a user other than every harness user (a separate OS user, the one real isolation), **or** the maintainer records the residual
in the operator file (`publish.accept_same_user`, off, the way ADR-033 Q2 records the clone's), **stating both conditions of D156** (the token is a fine-grained token scoped to **one repository**, and `main` of that repository is protected by a **ruleset**); (c) in the same-user deployment the right credential at the end is **D (an
App token of one hour and one repository)**, not C, **but PUB-5 no longer has to come before the first publish there** (D156). **DQ-PUB-9 (DECIDED, D155 and D156, 27 December; PUB-3):** publishing may be switched on while the
agent's shell and the Bridge share an OS user **only when both conditions hold and the operator states them**; the residual he was told is in section 10.

**Why not the console's GitHub connection (F5).** That token is **already a container secret** (delivered as the `gh` host file) and is the broad "all my repositories" class. Using it for the Bridge
would make the agent's own login the Bridge's publisher: the exact credential the agent can read. The Bridge's publishing credential is **a second, separate entry**, named for what it is
(`publish_github_token`), **never written to the profile, never mounted, never offered to a template**; the console's form for it (PUB-3) is the write-only form of HP1, on its own card, with an expiry
date (30 to 90 days, as ADR-033).

**Private repositories.** C and D work as they do for the clone: the token reaches the repositories chosen, public or private; the push goes to the same `remote` the clone came from (`Remote.URL()`,
validated, never from a request). A project onboarded from a remote the token does not reach answers `publish_credential_rejected` (section 7), not a leak.

## 3. The design

### 3.1 The steps (one `publish_branch` call)

1. **Gates, before any work.** `publish.enabled` (operator key, **off by default**); the principal's file grants `publish` (F8); the project and the workspace exist, the workspace is the project's and is
   a Docker workspace of this Bridge (section 8 for others); the agent exists in it; the credential file is present and passes the same file checks as ADR-033's (owner, `0600`, no group or other
   writable ancestor), and is **not readable by a harness that runs agents** unless the residual is recorded (section 2, `publish_credential_exposed`); **the project's own switch is on** (D151;
   `publish_project_off`). A failure is a closed word (section 7) and **nothing else happens**: an agent or a workspace that does not exist is `publish_not_found`.
2. **One at a time per project.** The project's root lock (the lock of the seed and the refresh): no publish and no refresh of one project run together, and a second publish of the same
   `<workspace>/<agent>` meanwhile is refused `publish_busy`. An **`idempotency_key`** (the same rule as the other write tools: 8 to 128 characters) makes a replay return the first answer and push
   nothing twice. **The answer is kept in `published.json`** (the last 20 keys of a project: the hash of the key, the closed outcome and the answer), so a replay after a **restart** of the Bridge still
   finds it (FIX-2130, P2-2 of #2139).
3. **The bundle, made inside.** The provider's closed call `Bundle(ctx, workspace, agent, base, max)` runs a helper container **exactly like the export's** (F6: no network, read-only root, work tree
   read-only, the closed git environment and the closed programs) with a **new fixed command** of `cirak-ws-run`, `bundle <agent> <base-sha> <max-bytes>`: it makes
   `git bundle create <scratch>/branch.bundle refs/heads/cirak/<agent> ^<base-sha>` for the **one** ref, and writes **nothing else** (no diff, no untracked files: **only commits are published**). The
   agent name is checked against A2's `^[a-z][a-z0-9-]{0,15}$` and the base against 40 hex digits **before** git is started. The helper works on a **running** workspace too (the work tree is a bind of
   the same host directory, read-only for the helper, as the export's); the bundle is whatever the branch pointed at when git read it. A branch that does not exist or has no commit since `base` is
   `publish_no_commits` ("nothing new on `cirak/<agent>`"). **`base`** is the commit the Bridge itself recorded when it made the agent's copy (A2: "the page shows each agent's start commit"), or the
   **last commit it published** for this agent (section 3.4): never a value from the request.
4. **The bundle, checked outside** (section 4), in a **throwaway bare repository** of the Bridge whose `objects/info/alternates` name the project's clone (read-only for it) and **not** in the shared clone
   (FIX-2130, P2-2 of #2138: a failed fetch leaves its objects, a success counts against the seed's own size bound), in the closed environment of the refresh: the same (private empty `HOME`, `GIT_CONFIG_NOSYSTEM`,
   `core.hooksPath=/dev/null`, `core.fsmonitor=false`, `protocol.allow=never` and `protocol.file.allow=always` set **only after** the file has been shown to be a regular file that `git bundle verify` accepts (P2-3 of #2138: `protocol.allow=never` alone makes a
   bundle fetch fail, and `protocol.file.allow=always` would let the same call fetch a **repository** directory), `gc.auto=0`, a **memory, file-size and CPU limit** (`setrlimit`) on every git child), no
   checkout, the working tree untouched. The bundle is **read from a file the Bridge
   copied out of the scratch directory through an `os.Root`, a regular file, no link, within the byte bound**. No git ever runs in the container's repository.
5. **The push**, by the Bridge, with git, from its own clone, in the closed environment plus the publish credential through a URL-scoped helper (never argv, environment, URL or the clone's
   `.git/config`): `git push --atomic --no-follow-tags -- <remote URL> refs/cirak/incoming/<ws>/<agent>:refs/heads/cirak/<ws>/<agent>`. **No `+`, no `--force`, no `--force-with-lease`,
   no `--delete`, no `--mirror`, no `--all`, no `--tags`**: the refspec is one fixed shape built element by element from validated names. **Before** it, `git ls-remote` of that one ref: if it exists
   and is **neither** the commit the Bridge recorded as its own last publication **nor** the tip it is publishing now (**nor** the recorded `pending` tip, step 6), the answer is `publish_name_taken` and nothing
   is pushed (a branch the Bridge did not make is never touched, even by a fast-forward); a remote ref **equal to the tip or to `pending`** means "already pushed" and the push is a no-op (FIX-2130, P2-2 of #2139). GitHub's own refusal of a non-fast-forward is a second wall for the race between the two commands.
6. **The record and the audit** (3.3), the answer, and the clone's refs updated (3.4). **An intent is written first** (FIX-2130, P2-2 of #2139, P2-4 of #2138): **before** the push, `published.json` gets
   `pending: <tip>` for the entry; **after** the push (or after an `ls-remote` that shows the tip already there) the entry's `commit` becomes the tip and `pending` is cleared. A crash or a failed write between the
   push and the record therefore leaves a `pending` that step 5 reads as "already pushed", never a branch the Bridge "did not make" that no later publish can pass.
7. **Optionally the pull request** (PUB-2, section 5).

### 3.2 The name

**Amended by section 18 (D168):** the name is now `<type>/cirak-<workspace>[-<agent>]`; what follows describes the first form, `cirak/<workspace>/<agent>`, which a branch published before D168 keeps.

`cirak/<workspace>/<agent>`: `<workspace>` is the workspace's name (A2: the one the person gave or the Bridge's `main` for the first), `<agent>` the agent's. Both are matched **by the Bridge** against A2's
`^[a-z][a-z0-9-]{0,15}$` (**the code's pattern governs**: `internal/overlay/workspaces.go`; the `{0,31}` of the first draft was wider than the code, FIX-2130, P3-4 of #2139; the remote name is at most 70 characters), and the whole name must pass `git check-ref-format --branch` (run as a check, in the closed environment). It is **always built here**, never taken from a
request: Chat chooses *which* agent, not a name. A remote that already has a branch `cirak/<workspace>` (a ref cannot be both a branch and a directory of branches, as in A2) is
`publish_name_taken`. A name below `cirak/` that the **person** wants (a better one for the pull request) is PUB-DQ-7: Chat could give a **suffix** `[a-z0-9-]{1,32}`, never a whole name; not in the
first slice.

### 3.3 The audit line and the record

An audit line `workspace_publish` (the AUDIT-01 family; attempt and result, as `workspace_action`): the principal, the project, the workspace id, the agent, the **branch name** (a closed, validated string),
the base and the tip (40 hex digits each), the number of commits, the bytes, the outcome (`pushed`, `refused:<word>`, `failed:<word>`), and for a pull request its number. **Never** a token, a URL with
credentials, git's output, a commit message, a file name, the PR title or body. The Bridge keeps a small record of its own, **`<registry_dir>/<project>/published.json`** (a decoder that refuses
unknown fields, written atomically): per **workspace id and agent** (not per name: A14's generations let a removed workspace be made again with the **same name and a new id**, FIX-2130, P2-4 of #2138), the workspace name, the **last commit pushed**, a `pending` tip written **before** the push (3.1 step 6), its time, and the pull request number; the keys of the idempotency answers (3.1 step 2) are in it too. A re-made workspace's first publish finds the remote ref equal to a commit recorded under a **former id of the same project, workspace name and agent**: that is "a branch the Bridge made", and the push goes only as a fast-forward of it (GitHub's refusal is `publish_remote_changed`). A person resets an entry with the console's "Forget this branch" action on the Publishing card (PUB-3; **a word, not a file edit**); until PUB-3 the entry is reset by the operator with `cirak publish forget <project> <workspace> <agent>` (PUB-1). It is what "a branch the Bridge made" means in step 5 and what the
next bundle's `base` is. The record is the Bridge's, outside every root the container sees.

### 3.4 How the project's clone learns the new branch

The checked bundle is fetched into the **throwaway bare repository** (3.1 step 4) as `refs/cirak/incoming/<ws>/<agent>`, **pushed from there**, and the repository is deleted. **Nothing hostile ever lands in the shared clone**:
after a successful push the Bridge **fetches the pushed branch back from GitHub** (a real transport: `fetch.fsckObjects` applies, which it does **not** for a bundle on git 2.43) into the clone as **`refs/cirak/published/<ws>/<agent>`** (FIX-2130, P2-2 of #2138): refs
outside `refs/heads` and `refs/remotes`, so **no refresh, no seed and no `verifyClone` reads them as a branch**; the clone's single-branch refspec is unchanged. They keep the objects alive for the
next incremental bundle and count against `projects.clone_max_bytes` (PUB-4: a published ref is dropped once the remote's default branch contains its commit, which the next refresh can see, or after a
number of days). After the **maintainer merges**, the ordinary refresh (ADR-033 A1, before the next first seed) fetches the default branch with the merged work, as it does today.

### 3.5 A stopped workspace

The helper does not need the workspace's container: the work tree is on the host (`<state_dir>/<id>/work`), the helper is its **own** short-lived container (F6), so **a stopped or never-started
workspace publishes**, and so does a running one. A workspace that is being **removed** (WS-DELETE) holds the same root lock and the answer is `publish_busy`. After a removal the branch lives on GitHub
and in the published ref; the removal receipt's text can say "published as `cirak/...`" (PUB-4).

### 3.6 What the workspace's own repository can and cannot do (FIX-2130, P3-2 and P3-5 of #2138)

On git 2.43 (tested by review #2138, **PUB-1 requires and tests that git; a newer git may behave differently and is tested before it is allowed**): a `refs/replace` ref does not change what `git bundle create` packs; an `info/grafts` that cuts the history gives a bundle with no prerequisites (check 2) or one whose fetch fails; a `.git/shallow` gives no prerequisites; `objects/info/alternates` of the container's repository **are followed** by `bundle create`, which is harmless **only while the helper container mounts nothing but its image, the scratch and the work tree** (a condition, pinned by a test of the container body). Each is a row of the hostile table (section 9). In a layout-2 workspace the agents share one uid and can write each other's `/work/<other>`: a branch of agent B can be forged by agent A. Same trust domain; said once here.

## 4. What the Bridge checks, and what each check stops

All of these run on the Bridge's side, after the helper, before anything leaves. Each is a closed word (section 7) and each has a test and a mutant in PUB-1.

| # | Check | Stops |
|---|---|---|
| 1 | The scratch directory holds **exactly** `branch.bundle`, a regular file, within `publish.max_bundle_bytes` (default 64 MiB); copied through an `os.Root`, no link followed | a link or a planted file read as the bundle; an over-size answer |
| 2 | `git bundle list-heads` shows **exactly one** ref and it is `refs/heads/cirak/<agent>`; the bundle format is v2 or v3, with **prerequisites** (a bundle with none carries the whole history: refused) | a bundle of every branch, a tag, another ref, a change of `main`, a "full" bundle that would hide an unrelated history |
| 3 | The file is a **regular file** that `git bundle verify` accepts **before** `protocol.file.allow=always` is set; the bundle is **v2, or v3 with no capability but `object-format=sha1`** (no `@filter`); `git bundle verify` against the **Bridge's clone** (through the throwaway repository's alternates): every prerequisite is a commit the clone already has, and **`base` is among them** | a branch that does not descend from a commit the Bridge knows; objects the Bridge cannot place |
| 4 | The fetch into `refs/cirak/incoming/...` of the **throwaway bare repository** (`--no-tags --no-recurse-submodules`), then **the strict check made explicit**: `fetch.fsckObjects` and `transfer.fsckObjects` **do nothing for a bundle** on git 2.43 (review #2138 P1-1: a tree with entries named `.git` and `..` was accepted), so the pack is checked with **`git index-pack --strict`** (or `git fsck --strict` of the tip in the throwaway repository), then `git rev-list --objects` is **connected**; then **the inflated size**: `git cat-file --batch-all-objects --batch-check` lists every object and one over **`publish.max_object_bytes`** (default 16 MiB) refuses (review #2138 P1-2: a 4.8 KB bundle of a delta chain inflated to a 256 MiB blob and 528 MB of resident memory), every git child of the check runs under a memory, file-size and CPU limit (`setrlimit`), and a **fetch of the pushed branch back from GitHub** finishes the job (3.4) | a malformed or truncated pack; a missing object; a hostile object (`.git`, `..`, a bad `.gitmodules`) git would reject on a real transport; a bomb; a hostile object left in the shared clone |
| 5 | **Bounds:** the commits since `base` at most `publish.max_commits` (default 200), the changed paths at most 5 000 (`git diff-tree -r --name-only --no-renames --no-ext-diff --no-textconv -z`, which reads trees only and runs **no** filter or driver; **`-z` and raw bytes**: without it a non-ASCII path is C-quoted with a leading quote and a prefix test misses it), no merge commit of another history (`git merge-base --is-ancestor base tip`) | a push that is a rewrite of history, a flood of commits, a tree no person can review |
| 6 | **The whole of `.github/` (`.github/workflows/` and `.github/dependabot.yml` among it) and `CODEOWNERS` are refused** (D151, PUB-DQ-4), `publish_workflow_change`, with the sentence "this branch changes the repository's CI or owner files; the Bridge does not publish them: push it by hand". The test is on **every commit** of `base..tip` (`git log -m --name-only -z`, merges included) and not on the net diff (a commit that adds a workflow and a second that removes it nets to nothing and is refused here), on raw bytes, and matches the entry named exactly `.github` as well as `.github/...`, and `CODEOWNERS` at the root, in `.github/` and in `docs/` | a token with the Workflows permission by accident; an agent that edits what runs with the repository's secrets or who must review it |
| 7 | The remote name is **built here** and passes `check-ref-format`; `ls-remote` shows the ref absent or equal to the recorded last commit | a branch of someone else overwritten, `main`, a name an agent chose |
| 8 | The push is **one refspec, never forced**; a non-fast-forward is GitHub's refusal (`publish_remote_changed`) | any history rewrite on the remote |

**Content leaves the building (FIX-2130, P3-3 of #2138).** D150 also means that a **secret the container can read** (a profile's `gh` host file, a token in a file of `work/`) can be committed by the agent and published to the project's repository with no person looking, and a **public** repository shows it at once. Not new relative to egress to `github.com`, but the record says it: a **public** repository is refused unless the project's own switch says so (PUB-3: the switch has a "this repository is public" notice and the Bridge reads the repository's visibility with the one call it already makes for a pull request).

**What the checks do not do, said plainly.** They do not read the **content** of the commits: a commit can add a backdoor, a secret, a hostile dependency or a script a workflow runs (section 6).
The maintainer's **merge is the review**; D150 puts the approval there and not on each push. They do not sign the commits (the author is whatever the agent set; the pusher is the token's owner).

## 5. The pull request (PUB-2)

`pull_request: {title, body, draft?}` on the same call (or a second call `open_pull_request` on a published branch). **Bridge-built request** to the REST API of `api.github.com` for the
project's own `owner/repo` (never from the request): `POST /repos/{owner}/{repo}/pulls` with `head` = the branch name, `base` = the clone's default branch (read from the clone, not from Chat), `draft`
**true by default**, `title` (at most 200 characters, no line break, printable) and `body` (at most 8 KiB). The body gets a **fixed footer** ("Opened by Cirak from workspace `<ws>`, agent `<agent>`; the merge is the maintainer's"), and a text with an `@` followed by a name character is **refused**, `publish_pr_mention`, with the sentence "the text may not mention a person with @", because rewriting text silently is worse than a clear refusal (PUB-DQ-6). The answer's URL is **built** by the Bridge from the number
(`https://github.com/<owner>/<repo>/pull/<n>`), never copied from the response. A pull request that exists already for that head is **found** (`GET /pulls?head=<owner>:<branch>&state=open`) and
returned, not made twice. If the branch is pushed and the PR call fails, the answer says **both** ("the branch is pushed; GitHub did not open the pull request: <word>"): a push is never rolled back.
The count behind `publish_pr_limit` is **not** counted from the record alone (nothing would lower it before PUB-4): PUB-2 makes the lookup it already needs, `GET /repos/{owner}/{repo}/pulls?state=open&per_page=100`, and counts the open pull requests whose head is below `cirak/` and which the record lists (FIX-2130, P3-3 of #2139). No label, assignee, reviewer or auto-merge is set in the first slice, and **no call but these two goes to GitHub**.

## 6. Threat model and the residual that matters

| Threat | What stops it | What is left |
|---|---|---|
| The agent reads or exfiltrates the credential | it is not in a container, a mount, a request, a log, an environment or an argv; it is read only through git's helper protocol by the Bridge's push; `untrusted` and every template are unchanged | **where OpenCode or any shell-capable harness runs as the Bridge's OS user, the write credential is readable by the agent** (section 2, FIX-2130): it is **worse** than the clone's read-only token, because it writes. The file is added to `claudeDenyList` (a belt for Claude's own tools only; PUB-1 pins it with a test and a mutant), `publish.enabled` refuses with `publish_credential_exposed` unless the file is another user's or the residual is recorded, and the right credential in that deployment is D. **DQ-PUB-9** |
| A hostile `.git` in the work tree makes the Bridge run a program | no git runs on it: only a bundle, made by git **inside** the helper with the programs closed (F6), and read here as a pack | a git bug in the pack or bundle parser, the risk the clone and the refresh already take from GitHub's own data |
| The agent publishes under another name, over `main`, over a branch of a person | the name is built here; one refspec; no force; `ls-remote` check against the Bridge's own record; the repository's branch protection | a token with `contents:write` can write any unprotected branch **if the Bridge's code were wrong**: the **ruleset on `main` is asked for** (deployment step), and PUB-1 has a test that no `refs/heads/main`, `refs/heads/<anything but cirak/>` and no `--force` ever reaches git's argv |
| A flood: a loop of `publish_branch` | one at a time per project, `publish.max_per_hour` (default 10 per project) and `publish.max_open_pull_requests` (default 5 per project, counted from GitHub's open list, section 5), refused in plain words (`publish_limit` and `publish_pr_limit`) | a person can raise the numbers |
| A huge or malformed bundle | the byte bound at the helper (`max-bytes`), at the copy, in the fetch; the commit and path bounds; the time bound (`MaxPublishTime`, 120 s) with `SIGKILL` and `cleanPartial` as the refresh | disk during the fetch (counted against `clone_max_bytes`; a clone past it is refused first) |
| A pull request text with a link or `@` | the length bounds, no `@name`, a fixed footer, draft by default | a link is allowed; the text is Chat's and the merge is a person's |
| **The pushed branch runs the repository's CI with its secrets** | the workflow files are refused (check 6); a draft PR; D150's bounds | **This is the real residual.** A workflow with `on: push` or `on: pull_request` of the **same** repository gets the repository's secrets (F10, UNVERIFIED). The agent can change a script, a test or a build file those workflows run, and the code runs on GitHub's runners **before a person sees the branch**. Mitigations that are the repository's, not the Bridge's: workflows that need secrets run only under an **environment with required reviewers**, or only on `main`/`pull_request_target` from a trusted base; `GITHUB_TOKEN` default permissions read-only. A **fork** removes it (a pull request from a fork gets no secrets): PUB-5, **PUB-DQ-1** |
| The Bridge's token is stolen from the Bridge | a short expiry (30 to 90 days) in the runbook; scoped to the named repositories; no `workflows`, no `administration`; D (an App) makes it one hour and one repository | until D, a stolen token writes any unprotected branch of the repositories it was made for |

## 7. Errors, in sentences

Each answer carries a **closed word** and **one fixed sentence**, with no GitHub text, git output, path or URL:

| Word | Sentence |
|---|---|
| `publish_off` | "Publishing is switched off on this Bridge." |
| `publish_project_off` | "Publishing is switched off for this project." (D151: the per-project switch) |
| `publish_credential_exposed` | "The publishing credential file can be read by a program that runs agents. Use another user's file, or the operator records that risk." (FIX-2130) |
| `publish_not_found` | "This project, workspace or agent does not exist." |
| `publish_timeout` | "The publish took longer than the Bridge allows (120 s) and was stopped. Nothing was pushed, or the branch is pushed and the record says `pending`." |
| `publish_not_granted` | "This principal may not publish." |
| `publish_no_credential` | "The Bridge has no GitHub credential for publishing. The person sets one in the console, or the operator in the file." |
| `publish_credential_rejected` | "GitHub refused the Bridge's credential for this repository (expired, or not allowed). The person renews it." |
| `publish_busy` | "Another publish or a removal of this project is running. Try again." |
| `publish_limit` | "Too many publishes for this project this hour." |
| `publish_pr_limit` | "This project has as many open pull requests from Cirak as the Bridge allows. Merge or close one." |
| `publish_no_commits` | "There is nothing new on `cirak/<agent>`. Commit the work on that branch first." |
| `publish_bad_bundle` / `publish_not_descendant` | "The branch could not be taken out of the workspace safely." / "The branch does not continue from the commit the workspace was made from." |
| `publish_too_big` | "The branch is larger than the Bridge publishes (bytes, commits or files)." |
| `publish_workflow_change` | "This branch changes the repository's CI or owner files (`.github/`, `CODEOWNERS`). The Bridge does not publish those; push the branch by hand." |
| `publish_name_taken` | "A branch of that name exists on GitHub and the Bridge did not make it (or it changed)." |
| `publish_remote_changed` | "GitHub refused the push because the branch moved. Nothing was overwritten." |
| `publish_protected` | "GitHub's branch rules refused the push." |
| `publish_pr_mention` / `publish_pr_failed` | "The text may not mention a person with @." / "The branch is pushed; GitHub did not open the pull request." |
| `publish_unreachable` | "The Bridge could not reach GitHub. Nothing was pushed." |

## 8. Several machines (ADR-042)

The bundle is the **one** thing that must come from the workspace's machine: it is a **new closed provider call** beside the export's (`Bundle(workspace, agent, base, max)`: a name, a name, 40 hex digits, a
bound; the answer a bounded stream of one file), carried by the same link. **The credential, the clone, the checks, the push, the pull request and the record stay on the server** (F9): a machine
**never holds the publishing credential**, which is the property that makes a Mac or a Windows machine of the person safe to add. A workspace of a machine that is off or whose link is down answers
`publish_unreachable`. ADR-042's list of what the Docker provider has beside the interface gains one line.

## 9. Slices (each a PR, RED first, mutants killed, reviews as always)

| Slice | What | Estimate (one worker, with its review fixes) |
|---|---|---|
| **PUB-1: the branch, end to end** (the smallest slice that closes the loop, **and not a release**) | `cirak-ws-run bundle` in the helper; `Provider.Bundle`; `internal/publish` (the checks of section 4, the throwaway repository, the push under a credential helper, `published.json` with the `pending` intent, the audit line, the limits, the idempotency key); the tool `publish_branch` **without** a pull request; `publish.enabled`, `publish.credential_file`, `publish.max_*` and `publish.max_object_bytes` keys; `claudeDenyList` for the credential; the operator's `publish` word and `publish_credential_exposed`; **the export's canary is the fixed one of review #2133 P2-1 (a random value per export, PR #2052 `faacae01`): a canary a repository can answer would undo "no program runs"**. **The credential is a file the maintainer makes**, read by a helper as ADR-033's. Tests: the fake daemon and **real git** (2.43), the remote a local bare repository (the https URL rewritten, as the clone's tests do), a table of hostile bundles (a second ref, a tag, no prerequisites, a foreign prerequisite, a prerequisite on a non-default branch, a truncated pack, a workflow change, a `.github/` or `CODEOWNERS` change including a non-ASCII path and one added and removed again, a name that is taken, a non-descendant, **`refs/replace`, a shallow file, an alternate, a graft, a tree entry named `.git` or `..`, a `.gitmodules` symlink, and a delta bomb**), a test that the **argv never contains `+`, `--force`, `main`**, a canary that no token reaches a log or an environment, a crash between push and record. Mutants for each check. | **L**: **about 5 working days** (FIX-2130, P2-3 of #2139: the two reviews' record says two to three review rounds for a slice of this size), plus review fixes |
| **PUB-2: the pull request** | section 5: the REST call, draft by default, the mention refusal, the existing-PR lookup, the open-pull-request count, the answer's built URL; a fake GitHub (`httptest` over TLS, the CN5 pattern) | **M**: about 2 days |
| **PUB-3: the console** | the write-only credential form (HP1 pattern; its own card; the expiry date; never the profile's login), the "Publishing" card (on/off, credential present and its expiry, the last publishes), `cirak doctor` lines, `can_publish` in the answer of `create_session{project}` | **M**: about 2 to 3 days |
| **PUB-4: upkeep** | published refs dropped when the default branch contains them; the removal receipt names a published branch; the count of open pull requests refreshed from the record | **S**: about 1 day |
| **PUB-5: a per-push App token, or a fork** (a decision, **later**) | D: the Bridge mints a 1-hour token narrowed to one repository per push. Or a **fork** of the project under the maintainer's account, the push to the fork, the pull request from it (no repository secrets in its CI). | **L** each: 3 to 4 days |

**The release is PUB-1 + PUB-2 + PUB-3** (FIX-2130, P2-3 of #2139): D150 is "publish a branch **and open its pull request**" (PUB-2) and D151 puts the credential form and **the switches** (the operator key and the per-project one, both from the console) in **the first release that can publish** (PUB-3). The estimate is therefore **about 5 + 2 + 2.5 working days** for one worker with the review fixes (9.5 on the figures above), not PUB-1's 3 days plus 2. PUB-1 is still the right slice to **build first** (nothing in it changes with the maintainer's answers, D151), and it cannot be released alone.

**UNVERIFIED across all slices:** a push to github.com with the credential helper (the tests use a local remote); GitHub's text for each refusal; the rate limits; the event rules of F10. The
**live check** (the maintainer's, on a repository he names, with the ruleset on `main` set): publish a one-commit branch; publish a second commit (an incremental bundle); try to publish a workflow
change (refused); try a name that exists (refused); open a draft PR; revoke the token and see `publish_credential_rejected`.

## 10. Decided (D150, D151, D152), and questions left

**Decided by D150 (27 December):** Chat may publish an agent's branch and open its pull request **without the maintainer's approval for each one**; the credential never enters a container; the Bridge
takes the branch out, checks it and pushes it; names only below `cirak/`; never `main` or another branch; never force; **the merge is his**.

**Decided by D151 (planner, 27 December, on this record's questions):**

- **PUB-DQ-2:** the operator key `publish.enabled` (off) **and** a switch **per project**, both set from the console.
- **PUB-DQ-3:** (a), a fine-grained token, C of the record; **the console form (the credential part of PUB-3) belongs to the first release that can publish**, because the maintainer enters every token in the
  console and never per container (D90); the file is the form's store.
- **PUB-DQ-4:** **the whole of `.github/` and `CODEOWNERS` are refused** (check 6 and `publish_workflow_change`, widened in this revision).
- **PUB-DQ-5:** draft. **PUB-DQ-6:** refuse `@` (`publish_pr_mention`). **PUB-DQ-7:** not now. **PUB-DQ-8:** the recommended way (the helper reads `HEAD`, the Bridge names the branch).

**Decided by D152 (the maintainer, 27 December, "Önerilen hepsi"), PUB-DQ-1: (a).** A published branch may run the repository's CI before a person has read it, for now. Bounds told to him with it: publishing is
switched on project by project; a branch that changes `.github/` is never published; for a repository whose CI holds secrets, an approval (an environment with required reviewers) is set up at GitHub first:
**the console says so where the switch is** (PUB-3). A fork stays a later option (PUB-5).

**Decided by D155 (planner) and D156 (the maintainer, 27 December, "Önerin ile devam edelim"), DQ-PUB-9: option 2 now, option 3 later.** Where a harness with a shell runs as the Bridge's own OS user, publishing may be switched on only when BOTH hold: (1) the publishing token is a fine-grained token scoped to **one repository**; (2) `main` of that repository is protected by a **ruleset** at GitHub. The GitHub App token (PUB-5) replaces this later, and **PUB-5 no longer has to come before the first publish on such a host**. The residual he was told: **an agent that reads the token can write the other, unprotected branches of that one repository.** The default stays: refused (`publish_credential_exposed`) until the operator states both. This enables publishing nowhere and accepts no ADR; the guard's logic is PUB-1's and PUB-3 changed only the words (section 13).

**Left for him (OPEN; none changes a D-item, and neither blocks building PUB-1):**

- ~~**DQ-PUB-9**~~ **DECIDED (PUB-3, task #2169): see "Decided by D155 and D156" above.**
- **A public repository** (review #2138 P3-3): refused unless the project's switch says so (section 4); the maintainer may prefer "never".

## 11. What this record does not claim

It builds nothing. It does not say GitHub's behaviour in F10 is as remembered. It does not make a **commit** (the agent does, in its workspace), does not pull a remote branch back into a workspace, does
not sign anything, does not resolve a conflict, does not merge, does not publish **uncommitted** work, does not publish to a second remote or another forge, and does not make "a push from
inside the container" safe: that way, with a profile's login, stays as it is (A1 section 5) and is **not** what Chat is given.

## 12. As built: PUB-1 (task #2137)

**Built (PUB-1, no pull request, off by default).** `cirak-ws-run bundle <agent> <base|-> <max-bytes>` (`internal/workspace/wsrun/bundle_linux.go`, the export's closed git, exits 5/6/7 for no repository, no branch, nothing new; 3 over the bound; 4 a git that ignores the overrides); `docker.Provider.Bundle` (the export helper's name and role, the bundle command, exactly one regular file handed over); `internal/publish` (copy through an `os.Root`, header read without git, `bundle list-heads`, `bundle verify`, fetch with `fetch.fsckObjects`, connectivity, commit and path bounds, workflow refusal, `ls-remote` of the one ref, the push of one fixed shape, the record `published.json` with a strict decoder, the audit line); the MCP tool `publish_branch {project, workspace?, agent}`; the keys `publish.*` (section 8) and the lifecycle word `publish`; the token file in the Claude deny list.

**Differences from the text above, said plainly.**

- **No start commit is recorded** (A2 says the page shows one; the code has none). `base` is the last commit the Bridge published for this agent (`published.json`); the first publication of an agent uses the helper's own "since the repository's remote-tracking refs" (`-`), and the Bridge then requires that **every prerequisite is an ancestor of its clone's HEAD** (`publish_not_descendant` otherwise). A workspace whose seed commit is no longer an ancestor of the clone's HEAD (a force-pushed default branch) is refused rather than guessed.
- **The credential helper is the operator's** (`publish.credential_helper`, checked like `projects.credential_helper`): the Bridge does not write a helper of its own in this slice. The token is never in argv, environment, URL or the clone's configuration (a test reads every git invocation of a publication for the token and its file's path).
- **Closed words that GitHub's answer would split** (`publish_credential_rejected`, `publish_protected`, `publish_pr_*`) are in the code's list but a failed push is `publish_remote_changed` and a failed `ls-remote` is `publish_unreachable`: git's output is discarded by design, so the Bridge cannot tell a refused token from a refused update. PUB-2 may read the exit status of a smaller, closed probe.
- **No idempotency key and no `publish.max_open_pull_requests`** (they belong to the pull request, PUB-2). `publish_not_granted` (a per-principal word) is in the list and not yet produced: the operator's words are the key and the lifecycle mode.
- An unknown project, a removed workspace and a branch that does not exist all answer `publish_no_commits`: the record has no word for "not found".
- The workspace must be **stopped or running alike** (A3 3.5); the helper reads the work tree read-only. The Bridge's `Bundle` still refuses a running workspace as the export does (`workspace_busy`) in this slice, because it shares the export's name and checks; a running-workspace bundle is PUB-1b if the maintainer wants it (DESIGN-QUESTION in the PR).

**Tests.** Real git over a local bare remote, a Bridge clone and an agent repository; the table of hostile bundles (second branch, `main` in the bundle, a tag, another branch name, no prerequisite, a foreign prerequisite, a truncated pack, not a bundle, an empty file, a link, over the byte bound, a workflow change, a dependabot change, a workflow change deep in the history, too many commits, too many paths, a name the Bridge did not make, nothing new, off, no or unreadable credential), the argv test (no force, delete, mirror, all, tag, `+` or push to `main`; one push of one fixed shape), the token canary, the record's strict decoder, the limits, the lock, the tool's boundary and audit, the lifecycle word, the config keys and the deny list.

**Not verified here.** A push to github.com, the helper against a real token, GitHub's wording for a refusal, the push of a real workflow-bearing branch, a real Docker helper (the fake daemon answers the exit code; the bundle command itself is tested with real git in `wsrun`).

### 12.1 FIX-2143 (task #2154): what review #2138 found, as built

- **P1-1** the objects are checked by `git index-pack --strict --fix-thin` on the pack part of the bundle, in a throwaway bare repository whose `objects/info/alternates` names the clone; a tree entry `.git`, `..` (any case) or a symlink `.gitmodules` is `publish_bad_bundle`.
- **P1-2** every git child runs under `ulimit -v` (512 MiB), `-t` (120 s) and `-f` (1 GiB of blocks) through a fixed `/bin/sh -c 'ulimit …; exec "$0" "$@"'`; `rev-list --objects --filter=blob:limit=<publish.max_object_bytes> --filter-print-omitted` lists the blobs over the bound (`publish_too_big`). The test builds a 1.4 kB bundle that inflates to 256 MiB (valid for an unlimited git) and sees it refused.
- **P2-1** `git log -m -z --name-only` over EVERY commit of the bundle; exact `.github` (whole directory) and `CODEOWNERS` (root, `.github/`, `docs/`), case-folded; a name git would quote is read as raw bytes.
- **P2-2** nothing of a bundle reaches the shared clone: the checks and the push run in the throwaway repository, and the clone only fetches the pushed branch back from GitHub into `refs/cirak/published/<workspace>/<agent>`. The clone is first checked as the seed checks a source (a real `.git`, no alternates, shallow, grafts, commondir, replace refs, hooks, and the origin URL the Bridge built): `publish_clone_unsafe`.
- **P2-3** the bundle is never fetched from: header read in Go, `bundle verify` and `index-pack` on the file, `update-ref` to the header's tip. `protocol.allow=never` stays. The test wrapper adds `protocol.file.allow=always` only to a git whose argv holds the built https URL.
- **P2-4** the record is v2, keyed by workspace id and agent; `pending` is written before the push; a remote ref equal to the tip is "already pushed"; the last commit of a former id of the same workspace name and agent is the Bridge's own. Resetting by a word (`cirak publish forget`) is not built here (limitation).
- **D155** `publish.accept_same_user`: with Claude in `single_user` mode and no such statement the process refuses to start and the publisher answers `publish_credential_exposed`; `cirak doctor` says it in one sentence. "Never in a container" is not "out of every agent's reach": the App token (PUB-5) is the better end.
- Words added: `publish_credential_exposed`, `publish_not_found`, `publish_timeout`, `publish_clone_unsafe` (produced); `publish_project_off`, `publish_pr_limit` (declared, for PUB-3 and PUB-2).
- Not built: the tool-level `idempotency_key`; `cirak publish forget`; the per-project switch (PUB-3).

### 12.2 FIX-2143-2 (task #2165): what review #2161 found, as built

- **P2-1 (D155, DESIGN-QUESTION 1 answered in the task text):** the guard fires whenever a harness with a shell may run as the Bridge's user or that cannot be known: Claude `single_user`, any configured OpenCode (URL, username, password, agents or models set; its file tools run as Cirak's own user in the live deployment, ADR-033 section 4), a Claude mode that cannot be read. Only Claude `two_user` with no OpenCode is safe. `publish.accept_same_user = 1` is the operator's statement that he knows it and that `main` is protected. The Claude deny list stays a belt for Claude's own file tools only.
- **P2-2 stuck sequences:** (a) a failed fetch back is healed: a publication whose last commit is not in the clone fetches the branch first (`publish_unreachable` if GitHub cannot be reached, `publish_base_lost` if it does not have it); (b) a rewritten branch is `publish_not_descendant` and (c) a base the agent's repository lacks (workspace made again; helper exit 8) is `publish_base_lost`; both sentences name the way out: the person deletes the branch `cirak/<workspace>/<agent>` the Bridge made, and the Bridge, finding the branch gone from GitHub, drops the stale entry and starts over. No `forget` command is built (DESIGN-QUESTION 2 stays: a person does it with GitHub, not with a file).
- **P2-3:** a publication is refused (`publish_clone_full`) while the clone's `.git` passes half of `projects.clone_max_bytes`; `git gc --prune=1.hour.ago` runs after each fetch back, so a replaced tip's objects go; the refs are one per workspace name and agent. Limitation: the refs of removed workspaces stay (a few bytes) until the clone is re-made.
- **P2-4:** `pack.threads=1`, `index.threads=1` on every git of a publication (the throwaway repository's `init` included).
- **P3:** the bound covers commits and trees (`cat-file --batch-all-objects --batch-check=%(objectsize)` on the pack alone, a delta's result size) and is inclusive; the limits' values are pinned by literals; the busy workspace is `publish_busy`; a damaged record is `publish_record_damaged`; the new words have error codes and are in the tool description; the agent name's shape in the tool is the publisher's `{0,15}`. Said, not built: the rate limit is in memory and global (P3-4); other CI definitions than `.github/` are published (P3-5, D151 as written); `checkClone` does not check `insteadOf`/`include`/proxy keys of the clone's own `.git/config`, the clone is the Bridge's own (P3-6); `publish_not_granted`, `publish_credential_rejected`, `publish_protected` stay declared and unproduced.

## 13. As built: PUB-2 (task #2168)

The record stays **PROPOSED**; this section says what was built for section 5 and its row of section 9, on top of PUB-1 (branch `feat/publish-branch`), and changes no D-item.

- **The calls (section 5, D150):** `internal/publish/github.go`. Two kinds only, to the constant `https://api.github.com`, for the registry's `owner/repo`: the open list (with `head=<owner>:<branch>`
  to find the branch's own pull request, without it to count) and `POST /pulls`. `head` is the Bridge's name, `base` the default branch the Bridge's clone names (`git symbolic-ref HEAD` in the
  clone, checked to a plain branch shape), `draft` **true** unless Chat says `false` (PUB-DQ-5), the title 1 to 200 printable characters on one line, the body at most 8 KiB with the fixed footer,
  and an `@` followed by a name character refused as `publish_pr_mention` (PUB-DQ-6). The URL of the answer is built from the number. A fake GitHub over TLS with a certificate for
  `api.github.com` signed by a test CA (the CN5 pattern, `httptest`) tests each answer: created, exists (before the push, and as a 422 after it), 401, 403, 404, 422, a rate limit (403 with
  `X-RateLimit-Remaining: 0`, 429), a redirect, an oversized and a slow answer, a malformed one, an untrusted certificate; and that no call but the two leaves.
- **Order:** the text, the default branch, the token, the branch's own open pull request and the count are all done **before** the push: any refusal there pushes nothing. After the push the pull
  request is opened (or the one found is returned); when GitHub does not open it the answer says both and the push stands. A call with nothing new and a `pull_request` opens the pull request of
  the branch already published (the remote branch must still be the recorded commit).
- **The count (FIX-2130, P3-3 of #2139), beyond one page:** one page of 100 is read; the open pull requests counted are those of a `cirak/` branch of the project's own repository that
  `published.json` lists (a fork's branch of the same name, a `cirak/` branch the Bridge did not make and any other branch are not). **A further page, or a full page, fails closed:** the publication
  is refused with `publish_pr_limit` (its sentence says so), because the Bridge cannot tell how many are its own. `publish.max_open_pull_requests` is 1 to 100 (a configuration outside it does not
  start).
- **The idempotency key (left out by PUB-1):** required on the tool; the entry of `published.json` keeps the first 8 bytes of the SHA-256 of the key and of the request (project, workspace, agent,
  title, body, draft), never the key. A finished publication (no `pending`, a commit, and a pull request when one was asked) is answered from the record, after a restart too, without a call to GitHub
  or the workspace; a different request with the key is `publish_key_conflict`; an unfinished one runs again.
- **The credential:** PUB-1 left the token to git's helper. The pull request needs it in an HTTP header, so the Bridge now asks the **same** helper for it, by git's credential protocol (`<helper>
  get`, `protocol=https`, `host=github.com`, `path=<owner>/<repo>.git`), started directly (no shell), with the publication's closed git environment, bounded to 10 s and 4 KiB of output; Cirak
  still never opens the credential file itself (the projects package's rule). It is read twice per publication with a pull request (for the calls before the push and for the call after it), held
  as a byte slice for those calls only and wiped after them; the helper's output buffer is wiped too. What Go keeps beyond that, the `Authorization` header string of the request, is collected by
  the runtime, not wiped. It is never in a log, an error, an audit line, a URL, an argv, an environment or the record; a test runs a canary token through the whole publication. The GitHub client
  verifies TLS against the system roots (TLS 1.2 or later), takes no proxy from the environment, follows no redirect, and bounds the time (20 s a call) and the size (8 MiB a list, 1 MiB the POST)
  of each answer; of GitHub's answers only a number, a state and a head are read, and its text never reaches a log or Chat.
- **Words:** `publish_pr_mention`, `publish_pr_text`, `publish_pr_refused`, `publish_pr_rate_limited`, `publish_pr_bad_answer`, `publish_key_conflict` (new); `publish_pr_limit` and
  `publish_credential_rejected` (a 401) are produced now. The audit line gains `pr` and `pr_outcome`.
- **Said, not built:** the console (PUB-3); refreshing the count from the record (PUB-4); the App token (PUB-5). The open pull requests are counted from one page; the record does not lower the count
  when a pull request is merged (GitHub's list does). A proxy is not supported for the API calls (git's own pushes follow git's configuration, which the closed environment empties). GitHub's
  refusals are told in closed words only: the reason GitHub gives for a 422 is never read.

### 13.1 FIX-2172 (task #2180, reviews #2178 and #2179)

- **A character reference is refused (P2-1 of #2178).** GitHub finds a mention in the rendered text, so `&#64;octocat` or `&commat;octocat` would be one. Every `&#` and every `&name;` in the title or the body is `publish_pr_mention`, whatever it renders: which reference renders `@` is GitHub's table, not the Bridge's. A bare `&` is text. That GitHub would mention on a reference is UNVERIFIED (no live call); refusing costs a writer `&amp;`, nothing more.
- **No hidden character in the body (P3-1 of both).** Like the title, the body refuses format characters (bidi overrides and isolates, zero widths, the BOM, the soft hyphen, the tag characters) and private-use characters; U+200D (the emoji joiner) is allowed.
- **The token bound is 300 bytes**, the bound PUB-3's form saves (P3-3 of #2179).
- **A replay says the draft state** the record kept (`draft` in the entry; P3-4 of #2178).
- **Said, not changed:**
  - The `@` check stays wide: an e-mail, `@Override` or `@types/node` is refused even inside a code span. Allowing a code span would mean the Bridge parses Markdown the way GitHub does, which is the gap P2-1 came from (P3-2 of #2178).
  - Chat's text may still carry a Markdown link or image, a cross-repository reference (a back-reference event in that repository) and a closing keyword (`Fixes #2`, which closes the issue when the maintainer merges). This is the residual of PUB-DQ-6: the reader is the maintainer and the merge is theirs (P3-3 of #2178).
  - Idempotency remembers the last key of each workspace and agent. A replay of an older key after a later publication runs again: it finds nothing new (`publish_no_commits`) or pushes the agent's newer commits, never twice the same (P3-4 of #2178, P3-2 of #2179).
  - The base is the branch the clone was made with, not GitHub's current default. After an upstream rename the create is refused (`publish_pr_refused`), so this fails closed (P3-6 of #2178).
  - `draft` is a default (PUB-DQ-5): with `draft: false`, a ready pull request asks the code owners for review at once (P3-7 of #2178).
  - The `Authorization` string is Go's and is never wiped (P3-5 of #2178, as section 13 says).
  - Go's system roots read `SSL_CERT_FILE` and `SSL_CERT_DIR` of the Bridge's own environment.

## 14. As built: PUB-3 part 1 (task #2169): the token form and the two switches

**Built.** The write surface of the console gains **three** `POST` templates (the sixteenth to eighteenth), all on `console.projects_socket` and with every check of ADR-031's S5 amendment: `/publish/token`, `/publish/switch` and `/projects/{name}/publish` (ADR-031 amendment of PUB-3; `WriteTemplates` is pinned at eighteen and `projects.ConsoleTemplates` at six; each has a refusal matrix and its own audit events `publish_token`, `publish_switch` and `project_publish`, with the closed action `set`, `clear`, `on` or `off`, **never a value**).

- **The write-only token form.** Body `{"action":"set","value":"…","expires":"YYYY-MM-DD"}` or `{"action":"clear"}`. **The value passes through the gate and the socket once, into `publish.Switches.SetToken`, which writes it to `publish.credential_file` (D151: that file is the form's store) atomically, 0600, and records only WHEN it was set and when it expires (`publish_switches.json`, the registry directory).** It is in no answer (the gate rebuilds every publishing answer: `{}` for a success, only the closed code and reason for a refusal), no log and no audit line; a store error carries a closed reason and no text. **Only a fine-grained token (`github_pat_…`) is accepted**: a classic token (`ghp_`, `gho_`, …) reaches every repository of its owner and cannot satisfy D156 condition 1 (`classic_token`). The token is at most **300 bytes** in all (what PUB-2 reads from the helper: a value PUB-2 would refuse is never saved). The expiry is required, after today and within 366 days (`bad_expiry`); it is the person's own statement, **nothing is enforced at the expiry** (the card, PUB-3 part 2, says "expired"; GitHub refuses the token). A credential path that is a link or a directory is never written through (`store`). **What the Bridge cannot verify, said:** that the token is scoped to one repository, and that it has the permissions the runbook names; it can see only its shape.
- **The switches, both off.** `publish_switches.json` (0600, atomic, strict; a file that cannot be read is "off" everywhere, and a write over a damaged file is refused). **A publication needs both**: the operator's key (`publish_off`) and the project's (`publish_project_off`), on top of `publish.enabled`, which stays the **availability** of publishing on this Bridge (the start-time checks of PUB-1 are unchanged and a Bridge started without the key has no routes: `publish_disabled`). Without a store (only a test builds one so) the publisher is PUB-1's.
- **The same-user guard, as asked by D155 and D156.** Switching the operator's key **on** where `sameUserHarness` is true (Claude `single_user`, any configured OpenCode, a Claude mode that cannot be read) needs **both** statements in the body (`one_repository`, `main_ruleset`), else `same_user_unstated`; the statement is recorded with the switch and dropped when it is switched off. The guard's logic is PUB-1's: the start-time refusal still needs `publish.accept_same_user = 1` in the operator file, and the publisher still answers `publish_credential_exposed` without it. The sentences of that key, of `cirak doctor` and of the refusal at start **name both conditions and say the Bridge cannot verify either.**
- **A public repository.** `publish_public_repository`: a repository the Bridge does not **know** to be private is treated as public, and the project's switch must say so (`public_ok`, dropped when the project's switch is turned off). The visibility is read by a narrow `publish.VisibilityFunc`; **PUB-2's GitHub client is not built, so none is set and every repository is "unknown"**: until PUB-2 a project's switch always needs the explicit yes.

**Said where the switch is (the console's text, PUB-3 part 2):** CI runs on a published branch **before a person has read it**; a repository whose CI holds secrets needs an environment with required reviewers first (D152); a public repository needs its own explicit yes; the two statements of D156 are asked the first time, in plain words, and the page says the Bridge cannot verify them.

**Part 2** is section 15.

## 15. As built: PUB-3 part 2 (task #2169): the card, "Forget this branch", `can_publish`, the doctor

**The card.** The project pages carry a **Publishing** card (`dashboard-publish.js`, a script of its own: 8 KiB cap `maxPublishBytes`, outside the D94 sum; **the cap of no existing script was changed**; a page loads it only when a form or a button of the card is there, that is when publishing is configured and `console.projects_socket` is on). The list page: the state in words, the **write-only token form** (a `password` field, the expiry date, "Remove the token"; the value is cleared from the field before the request goes out and is never shown again), the operator's switch and, on a host where a harness may share the Bridge's user, the **two statements** as two checkboxes the switch cannot be turned on without. The project page: the project's switch with the explicit **public yes**, the **last publishes** (workspace, agent, commit to twelve hex digits, when, `cirak/<ws>/<agent>`, "push not confirmed" for a pending one; at most twenty, newest first, a row whose names are not of the publisher's shape is not shown) and "Forget this branch" (two clicks: the first says what the second will do). The texts say where the switch is (D152): **CI runs on a published branch before a person has read it**, a repository whose CI holds secrets needs an environment with required reviewers first, a public repository needs its own explicit yes, and the Bridge **cannot verify** either statement. The card reads `publish.Switches.Status` and `publish.ListPublished` through `cmd/cirak/projectpages.go` and nothing else; **an unreadable state is "Problem"**: the card says so and offers no switch. Everything is text through `html/template` and `textContent`; no inline script; the CSP is unchanged.

**Forget this branch.** `POST /projects/{name}/publish/forget` (the nineteenth template; `{"workspace":…,"agent":…}`; audit `project_publish_forget`, outcome `forgotten`) and `cirak publish forget <project> <workspace> <agent>` do the same: the entries of that workspace name and agent leave the project's record of publications, so the Bridge **stops calling the branch its own**. **Nothing is done at GitHub**: the branch stays there, and a later publication under that name is refused (`publish_name_taken`) until the person has deleted it. It takes the project's lock, now **process-wide** (a publication and a forget of one project do not run together: `busy`); the command is another process, so it says to run it when nothing is being published. A name the Bridge has no record of is `not_recorded`.

**`can_publish`.** The answer of `create_session{project}` carries `can_publish` (a boolean, **always present**; the golden contract file `tool_contract.golden.json` was regenerated for it and for one sentence of the tool's description): true only for a **seeded** workspace of a project for which `publish.Publisher.Ready` says a publication would not be refused for a reason of the person's (the key, the two switches, the guard, the public yes) or of the credential (`publish_no_credential`). It is the publisher's own gate (`personsGate`), shared with `Publish`, so the two cannot disagree (a test pins it); it calls nothing outside. The refusal words gain `publish_public_repository`.

**`cirak doctor`.** New lines: the operator's switch on or off, no token set (warning), a token that expires within 14 days (warning), a token that has expired (warning; nothing is enforced), a state file that cannot be read (warning). No line shows a token or a path of it.

**Repository visibility (PUB-2).** Not built: `publish.VisibilityFunc` is nil, every repository is "unknown" and treated as public. PUB-2 sets it from its own client; there is **no second client**.

**DQ-PUB-9.** Decided open → decided (D155, D156). **PUB-5 need not come before the first publish on such a host**; the two statements, the one-repository fine-grained token and the ruleset on `main` are what stand in its place, and the Bridge cannot verify them.

## 16. As built: WALK-25 (task #2184): publishing from end to end, and the maintainer's page

`cmd/cirak/wswalk25_realdocker_test.go` is the whole way in one real-Docker case (GitHub Actions only, like WALK-24): the token entered in the console's form, the operator's switch with both D156 statements, the project's switch with the public yes, `publish_branch` with a draft pull request from an agent of a layout 2 workspace, a second publication that moves the **same branch** and finds the **same pull request** (no second creation), a change of `.github/` and a CODEOWNERS file refused, a running workspace (`publish_busy`), a restart of the Bridge (the switches and the idempotency record survive; a replay asks GitHub nothing), a removal, and "Forget this branch". The remote is a local bare repository (the URL the Bridge builds is rewritten for git), GitHub is a fake in process behind `publish.NewGitHubOver` (the address stays `https://api.github.com`), and `installPublish` is `wirePublish` after its checks with the git runner and the client given: nothing else differs from what `main` runs. The token appears in no argv, environment, audit event, record or answer the case could see, and every call GitHub received carried the token entered in the form.

**Where the parts do not fit (named, not changed; the sentence is what a person gets):**
1. No token file yet: the Bridge does not start, `publish: projects.credential_file cannot be inspected`, which names the wrong key (it is `publish.credential_file`), and the form that would write the file exists only on a running Bridge. The operator makes an empty `0600` file first.
2. Until PUB-2's visibility client reads a repository, every project's switch needs the public yes (`publish_public_repository`), a private repository included.
3. A running workspace answers `publish_busy`, "this project is being published or removed; try again": trying again does not help, the workspace must be stopped.
4. A layout 1 workspace cannot publish (`/work` is the repository; the bundle reads `work/<agent>`): `publish_not_found`, "this project, workspace or agent does not exist".
5. A CODEOWNERS file is refused with the sentence about the repository's CI workflows.
6. A removed workspace answers `publish_no_commits`, "nothing new on the agent's branch".

The maintainer's page is `docs/deploy/PUBLISHING_RUNBOOK.md`. The record stays PROPOSED; no D-item is changed.

## 17. As built: FIX-W25 (task #2198): the six places of the walk, by D158

Each place section 16 named is closed, RED first, and the real-Docker case follows each change (it now expects the new words; it runs in GitHub Actions only).

1. **Publishing is switched on from the console alone.** `checkPublish` refuses the helper and a token file that is there but unsafe (naming `publish.credential_helper`, `publish.credential_file`), but **no token file, an empty one or one just removed never stops the Bridge from starting**: `projects.CheckCredentialFile` and `CheckCredentialHelper` are the two halves of `CheckCredential` (which keeps its keys for the projects), `CheckCredentialNamed` takes the keys. The card says "not set up yet" and, for a file the Bridge will not use, why (`Status.TokenUnusable`: saving the token again writes the file afresh); an empty file is "no token". The doctor says the same with the right key. Publication and `can_publish` use one test, `credentialSet`: a usable file that holds something. The sentence of `publish_no_credential` says "not set up yet" and where to enter the token; with no token the visibility is never asked and the answer is this one, not the public-repository one.
2. **The visibility client.** PUB-2 built none. The publisher reads `GET /repos/<org>/<repo>` with the publish token (the same helper call and the same client as the pull request's calls) and takes ONE flag, `"private"`; `true` is private and needs no public yes, anything else (public, a status, a shape it does not read, no token, a timeout of 8 s) is unknown and treated as public. A publication asks afresh; `can_publish` keeps a known answer for a minute. `Config.Visibility` stays as the seam of a test.
3. **A running workspace: `publish_workspace_running`.** The "best" (publish without a stop when no run is going in that agent's copy) is NOT done: the record of runs is the Bridge's own memory (`Provider.AgentRunning`), which a restart forgets while the runs go on in the container, so "no run" cannot be shown from the record. The word says to stop the workspace (its work is kept). `publish_busy` is only the project lock now.
4. **A layout 1 workspace: `publish_layout_old`.** The "best" (publish its `/work`) is NOT done: the bundle names exactly `refs/heads/cirak/<agent>` and the Bridge checks it, while layout 1's repository is on its default branch; naming it needs either a scratch repository in the helper or a looser check of the heads, a change of the helper and of the acceptance that is a decision of its own. The helper tells layout 1 by its own exit code (9: no `/work/main`, but `/work` is a repository); an older wrapper answers 5, which stays `publish_not_found`.
5. **Own sentences.** `publish_codeowners_change` (a CODEOWNERS file, anywhere the protected list reaches; `.github/` otherwise keeps `publish_workflow_change`) and `publish_workspace_gone` (a workspace of that name was removed; a name that never existed or an unknown project is `publish_not_found`, no longer `publish_no_commits`).
6. **A token that is wrong.** When a git call to GitHub fails (git's own message is discarded by design), one call with the token says why: 401 is `publish_credential_rejected` ("GitHub did not accept the publish token (wrong, revoked or expired) ... enter a new one in the console's Publishing card"), 403 (not a rate limit) and 404 are the new `publish_token_scope` (another repository's token, an organisation that has not approved it, or missing permissions), and anything else keeps `publish_unreachable` or `publish_remote_changed`. `publish_protected` has no producer and the page no longer names it.

The maintainer's page (`docs/deploy/PUBLISHING_RUNBOOK.md`) is rewritten and shorter, and says plainly what a token of one's own account can still do (D158 item 2): merge where no other person must approve, write tags and other branches; the rulesets for `main`, for tags and for release branches are the narrowing, with every bypass list empty. The record stays PROPOSED; no D-item is changed.

### 17.1 FIX-2203 (task #2209, review #2204 part 3)

The start check of section 17 point 1 is narrowed further: **only the HELPER refuses the start**. A token file in ANY present state (an empty 0644 file made by `touch` above all, a mode others can read, a link, a dangling link, a directory, a FIFO, two links) leaves publishing "not usable": a publication and `can_publish` answer `publish_no_credential` (`credentialSet` is the one test), the card says why (`Status.TokenUnusable`; `TokenNotRegular` says "remove it on the host", because the form never writes through a link or a directory), and the doctor warns with the key's name. The directory of the token file is told by the doctor when it is missing or open to others (`projects.CheckCredentialDir`). The page's table gains `publish_pr_refused` and says which token fault ends as which word (a token without Contents write ends as `publish_remote_changed`; the probe is a read with Metadata, which every token has), and step 1b's check includes the merge call. Listed, not done: `can_publish` can wait up to 8 s for GitHub once a minute per project (P3-4: answer from the cache and refresh in the background); the bundle helper does not take the workspace's lock, so an autostart between the check and the read may tear the bundle, which every check of the Bridge refuses (P3-7).

## 18. Conventional branch names (D168, task #2339)

**Decided (D168, the maintainer, 2026-12-28, #117):** published branches are `feat/cirak-<name>`, `fix/cirak-<name>` and the like, in place of `cirak/<workspace>/<agent>`. His limits: the type from a closed list, the `cirak-` part required (it is how the Bridge knows its own), branches published before keep their name. This section amends 3.2 (the name) and 5 (the pull requests counted); the rest of A3 stands.

**The name.** `<type>/cirak-<workspace>` for a workspace's **only** agent, `<type>/cirak-<workspace>-<agent>` otherwise. `type` is one of `feat` (the default), `fix`, `docs`, `refactor`, `test`, `perf`, `chore` (his "bug" is the convention's `fix`); `publish_branch` takes it as an optional `type`, and the caller still gives no branch name. "Only agent" is **what the record says**: no other agent of the same workspace name has an entry. The Bridge does not count the agents in the workspace's directory, because that directory is the agent's own and a hostile agent could shape the count; the record is the Bridge's. The name is chosen at the **first** publication of an agent and then written into its entry (`branch`), so a second agent appearing later never renames the first one's branch; the second one gets the long form.

**Ownership is the record, not the prefix.** A branch is the Bridge's when the project's `published.json` lists it for the entry that publishes it. An entry written before D168 has no `branch` and means `cirak/<workspace>/<agent>`, which goes on under that name. The record's loader refuses a `branch` that is not of the two shapes the Bridge writes. The open pull requests of section 5 are counted by the record's list (the head must be one of them and of the project's own repository), no longer by the `cirak/` prefix.

**The type does not change for a branch that is published.** A call that asks for another type than the recorded one is `publish_type_changed` and moves nothing; a call with no type goes on under the recorded one (and a branch of before D168 has no type: asking for one is the same refusal). The type is part of the request's hash, so the same `idempotency_key` with another type is `publish_key_conflict`.

**Collisions.** (1) A workspace `x-y` with agent `z` and a workspace `x` with agent `y-z` would both be `<type>/cirak-x-y-z`: the second to publish is `publish_name_clash` (the record gives the name to the first, compared without regard to case), nothing is pushed, and renaming the workspace or the agent is the way out. (2) A branch of a person with the same name is `publish_name_taken`, as before: the remote is asked first and the record must own the tip. (3) Case: the Bridge writes lower case only, and the comparison with the record ignores case, so a person's `Feat/cirak-main` is read as the same name. (4) A branch called exactly `feat` on the remote blocks `feat/...` (a ref cannot be both a branch and a directory of branches): GitHub refuses the push and the answer is `publish_remote_changed`; the person renames or deletes their `feat`.

**What the person at GitHub changes.** A ruleset or a CI trigger that names `cirak/**` no longer matches new branches: add the seven exact patterns `feat/cirak-*`, `fix/cirak-*`, `docs/cirak-*`, `refactor/cirak-*`, `test/cirak-*`, `perf/cirak-*` and `chore/cirak-*` (the runbook says where; a pattern that starts with a star and a slash is not used: it would also cover `release/cirak-x`). Branches already published stay `cirak/<workspace>/<agent>`, so `cirak/**` is needed too while old ones live.

**Going back to rc.26.** The record gains a `branch` key per entry once a branch is published under the new rule; rc.26's strict reader refuses a record with an unknown key (`publish_record_damaged`). Before going back, publish nothing under the new names, or restore the record from before; `cirak publish forget` removes entries one at a time.

**Not changed:** the local branch inside an agent's repository (`cirak/<agent>`, section 3.1: the bundle names exactly that ref); the refs the Bridge keeps in its own clone (`refs/cirak/published/<workspace>/<agent>`, `refs/cirak/incoming/...`).
