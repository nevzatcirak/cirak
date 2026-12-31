# ADR-038 Amendment A14: a person removes a workspace (task #1973, WS-DELETE, D134)

Date: 2026-12-26. Status: **PROPOSED** (task #1973; slice 1 of 3 is built, the rest is stated in section 8). Extends ADR-038 6.2, 6.3 and W6 (delete, D67 Q2) and ADR-038 A12 (the workspace's own uid
removes what its tools made). It changes **no D-item**: D67 Q2 ("delete only after a verified export; timers off unless the operator turns them on") holds as written, and the one thing that would
change it is a design question (DQ-1). D134 (#117): "a workspace cannot be deleted by the person in production (`Deleter` is not wired). rc.23, before container sharing: WS-DELETE." Facts are
marked **VERIFIED** (read in the code of `main` `73e9714c`) or **UNVERIFIED**.

## 1. What was missing, found by reading the code (VERIFIED)

The task said "wire it": the provider's `Delete`, the lifecycle manager and the cleaner exist. They do, and more is missing than a wire:
1. **No `Deleter` is given to the manager in production** (`cmd/cirak/workspacelife.go`: "no Source, no Sessions and no Deleter"), and the Docker provider's `Config.Delete` is nil (delete off).
2. **There is no export `Source` anywhere in production.** `wslife.Source` (the in-workspace producer of the export of 6.3) has implementations only in tests. Without an export there is no receipt, and
   `Provider.Delete` accepts only a dormant workspace whose receipt re-verifies. `Provider.Archive` is `provider_not_built`.
3. **There is no `Sessions` implementation** (`ArchiveAll`, `NotArchived`): the archive of a workspace's sessions that 6.2 requires before delete.
4. **A deleted workspace blocked its own root.** A deleted record stays as a tombstone: `Provider.Create` matched it by ID and handed it out (or refused a different spec as a conflict), the ensurer
   treated it as the workspace, and `Binder.Lookup` answered `project_not_live` for the project ("nothing re-binds it", said a test): so after a delete a project could never be opened again.
5. **No operator surface**: the console socket has two templates (`start`, `stop`) and says "no delete"; `cirak workspace` has only `apps`; the admin channel has `release_guard` and `status`.

## 2. The rule of removal (no new rule)

A removal is the transitions of 6.2 in one order, **on request**, each with its own audit lines (reason `operator_remove`), and **any refusal of any step refuses the removal**. The workspace is **unchanged, except that it is stopped (after step 1) and, after step 4, dormant with its sessions archived** if the provider's delete then refuses; the person is told which (the closed word of the refusal and the audit lines say how far it went). **A `failed` workspace whose compute is down is removable like a stopped one** (review #1983 P3-4); a `creating` one, a tombstone and one the daemon still reports running are refused:
1. **Stop**, when it runs, under the evidence of a stop (an execution, a held guard, an attached human, or evidence that cannot be read refuses: `workspace_busy`, one refused line).
2. **Export** (6.3) into `<artifact_dir>/<id>/<UTC stamp>/` with its manifest and `not_kept` list; bounded by `artifact_max_bytes` (over it: `workspace_export_over_bound`, the workspace stays stopped).
3. **Stashes stop it** (`workspace_has_stashes`), before anything is archived: the export keeps its verified copy for the next try, nothing else changes.
4. **Archive the sessions** (the overlay label of ADR-022, never a deletion), record the workspace **dormant** with the export's receipt.
5. **Delete** by the provider: it re-verifies the export (hashes, sizes, modes, owner), removes the proxy and the container, the networks and `<state_dir>/<id>` (the workspace's own uid empties what the Bridge cannot, A12), and records `deleted`.

**Never through Chat.** Chat has no tool for it and the console socket's `{start, stop}` templates stay as they are in this slice. **A host workspace is never removed.** **Exports are never deleted**
(6.3: "the record of the work"): they stay under `<artifact_dir>/<id>/` after the workspace is gone, and the audit line of the delete says how many files and bytes it kept.

## 3. What a person is told before (the confirmation, for the console and the CLI)

The text is closed, built from the template's own list, and names what is lost and what is kept:
- **Kept:** an export in the artifact directory: a git bundle of every branch, the diff of the working tree, the untracked files, the session transcripts, and a manifest with their hashes.
- **Lost:** the container and its files; **what is not pushed and not in the export**: **changes inside a nested repository** (a gitlink or an embedded repository directory: the diff never looks inside one, review #2065 P2-1), **special files** (pipes, sockets, devices: the untracked tar keeps regular files and links only), ignored files, stashes (a workspace with stashes is refused until they are applied or dropped), the reflog, local git
  configuration and hooks, **caches and downloads** (the Go module cache, npm, Maven, pip and the toolchains installed for it: HOME-CACHE, ADR-038 A10), anything over the export's bound.
- The workspace's sessions are **archived** (they stay listed as archived until their files are gone with the workspace).
- A project's workspace: the **project, its clone and its registry entry stay**; the binding is released and the next `create_session{project}` makes a new workspace (below).

## 4. The binding is released; retention (built in slice 1)

A deleted record is a **tombstone** and a tombstone is **no workspace**: `Provider.Create` makes a fresh workspace over it (the old status, receipt and
spec do not conflict with a workspace that is gone), the ensurer does not take it as `have`, and `Binder.Lookup` answers "not bound" for a deleted record (an inert **failed** one still holds its root).
The seed marker and the state directory went with the delete, so the new workspace is seeded again from the clone. **Retention:** the tombstone stays in `workspaces.json` until the root is opened again
(then it is replaced) and takes no slot of `max_workspaces`; the export directory is never removed; the audit lines (attempt and result for stop, dormant, delete) are the record. Tests:
`TestCreateOverATombstoneMakesAFreshWorkspace`, `TestAProjectWhoseWorkspaceWasRemovedGetsAFreshOneSeededAgain`, `TestLookupTreatsADeletedRecordAsNoBinding`, and the old test that said a tombstone
"binds" its root was changed to say the opposite (`TestATombstoneIsNotLiveReleasesItsRootAndBoundRootsLeavesItOut`).

**A removed workspace's ID is never issued again (review #1983 P2-1, ADR-038 A5 section 3: "a name is never reused after a delete").** The ID of a root's workspace was derived from the Bridge and the root alone,
so a new workspace after a removal had the **same** `ws_<26>`, host names, cookie scope, container and network names and artifact directory: a service worker, a cookie or a bookmark of the dead workspace would have met
the new one. The ID now has a **generation**: generation 1 is today's derivation unchanged (**no workspace that exists changes its ID**), generation n adds n to the digest's input; a root's workspace is the first
generation whose record is not a tombstone, and a tombstone's ID is never handed out again (a root can be removed and made again 63 times; the 64th removal leaves it refused with `workspace_quota`). Every generation
of a configured root maps back to the root (`RootOf`), and a bound project's by its record, so a dead workspace's sessions are still its root's. The old host answers as unknown because its record is deleted (A5).
**Found while fixing:** the daemon's `List` reported a record with no container as `failed`, so a tombstone looked like a live failed workspace to the ensurer and a dormant one like a failed one; a tombstone is now
reported `deleted`, a dormant record `dormant` (a stopped record whose container vanished is still `failed`). The reconciler and every caller of `List` therefore see a long-lived tombstone as deleted and skip it; it
costs one record, no slot and no container.

## 5. Timers stay off

The lifecycle manager of the Bridge is made **manual** (`wslife.Deps.Manual`): no workspace goes dormant or is deleted because of `dormant_after_days` or `delete_after_days` (they are read and unused, and
now cannot act even if a later change copies them), and the idle stop and the autostart are untouched. Only the operator's `Remove` exports, archives and deletes. This keeps D67 Q2 ("timers off unless the
operator turns them on") true while the pieces they need are wired (DQ-2).

## 6. Audit

Every step writes the lines it always wrote (`attempt` and `result` of `stop`, `dormant`, `delete`) with reason `operator_remove`; a refusal before anything ran is one `refused` line (`remove`, or the
step's own: `stop`, `delete`) with a closed reason (`busy`, `export_off`, `delete_off`, `host_workspace`, `gone`, `not_ready`, `not_stopped`, and the delete's own: `not_dormant`, `no_receipt`, `export_unverified`, `stashes`, `sessions_not_archived`); a step that ran and failed is that step's `failed` result line (`stashes`, `export_over_bound`, `export_failed`, `export_unverified`, `archive_failed`, `record_failed`). The console's
`workspace_action` line (who, which workspace, the action, the outcome) is added with the surface in slice 3. Nothing of a path, a container, a daemon text or an export's content is in any line.

## 7. What slice 1 built, and what it did not (VERIFIED by tests)

Built: the tombstone release (provider, ensurer, binder); `wslife.Manager.Remove` (stop, dormant by request, delete; `Manual`; `SetRemoval`); the production `Sessions` over the Claude harness's listing and the
overlay (`workspaceSessions`: only sessions whose directory is in that workspace's `work/`, an unreadable listing is an error and never "none"); the provider's delete configuration, only when the artifact
directory is one the provider accepts; the wiring in `main`. **A removal is still refused in production** (`workspace_export_off`) because there is no export source: nothing is exported, archived or
deleted by this slice on a real Bridge. That is deliberate: the part that touches a repository of an agent is the next slice and has its own review.

### 7a. What slice 2 built (task #2049; VERIFIED by tests, and in the real-Docker case on the runner's daemon)

The export source is wired: `installRemoval` gives the manager `Provider.ExportSource(artifact_max_bytes)`. A **stopped** workspace (a running one is `workspace_busy`) whose `work/`, `claude/` and `cache/` are the directories the Bridge pinned is exported by a **helper container** of the workspace's own image and uid (`cirak-export-<id>`, role `export`): no network, no environment, no capability, `no-new-privileges`, a read-only root file system and a 64 MiB `noexec` tmpfs, the parts volume read-only, **`work/` mounted read-only at `/work`**, and one empty directory under the workspace's cache (`cache/export-scratch`, made for each export with the container user's and the Bridge's named entries, removed after) writable at `/scratch`. Its one command is `cirak-ws-run export <max-bytes>`; the helper's run loop is the cleaner's (`runHelper`), so a container of that name that is not this Bridge's export helper of this workspace is refused and never removed, and whatever happens after the create the helper is stopped and removed.

`cirak-ws-run export` runs **git inside the container**, never on the host. Its environment is closed (no `HOME`, `GIT_CONFIG_GLOBAL` and `GIT_CONFIG_SYSTEM` `/dev/null`, `GIT_OPTIONAL_LOCKS=0`) and every command carries `core.hooksPath=/dev/null`, `core.fsmonitor=false`, `core.pager=cat`, `diff.external=` and `safe.directory=/work`, with `--no-ext-diff --no-textconv`. **Found by the test of this slice:** that is not enough. `git diff` runs a *filter driver's clean command* over the working files to compare them, and the driver is named by the repository's own `.git/config` and `.gitattributes`, i.e. by the agent. Before anything else the command therefore reads the filter drivers the repository configures and replaces every `clean` and `smudge` by `cat`, every `process` by nothing and every `required` by false. The test puts a script behind every one of them (fsmonitor, hooks, pager, external diff, textconv, clean, smudge, process, `required`, an alias, a driver name with a dot) and asserts that none ran.

It writes under `/scratch`, each file cut off at the bound: `work.bundle` (every ref; **absent for a repository with no ref**), `working-tree.diff` (tracked and staged changes against HEAD, binary; against the empty tree when there is no commit), `untracked.tar` (untracked files that are not ignored; regular files, links as links and never followed, nothing else); `work-files.tar` (FIX-NO-REPO-REMOVE, #2812: the files of the work tree that no repository holds, all of it when there is none, by the same rule: regular files and links as links, **never an empty directory, a socket, a pipe or a device, which are not kept and not counted** (FIX-2815); never written for layout 1, whose untracked files are `untracked.tar`; always written, empty or not, when the manifest says `"layout": "no_repository"`, which `Verify` checks) and `stashes` (the count). Exit 0, 1, 3 (a file passed the bound: `workspace_export_over_bound`), 125 (not its command line, or an old wrapper). The Bridge reads those files through a root of the scratch directory (a link, a directory, a file with two links, a file over the bound or a stash count that is not a plain number is refused), adds `transcripts.tar` (every regular `projects/**/*.jsonl` of `claude/`, read by the Bridge, no link followed) and hands the items to `wslife.Export`, which writes the export of 6.3. `NotKept.Stashes` is the helper's count, so a workspace with stashes is refused by the delete as before.

**Nested repositories (FIX-2052, review #2065 P2-1):** the diff is made with `--ignore-submodules=all`, because `git diff` over a gitlink runs `git status` inside it with that repository's own `.git/config`, and a `filter.<x>.clean` there is a command (`TestExportRunsNothingANestedRepositoryNamesAsACommand`). What the nested repository holds (its commits and its working tree) is not in the export; the surfaces' text of section 3 says so (P3-1, P3-4). Not counted into `NotKept` here (open: the manifest does not say how many entries were skipped).

**Layout 2 (ADR-022 A2 2.1; found when main moved under this PR):** a workspace made after SHARE-1 has `/work/<agent>/`, each its own repository, and `/work` itself is not one. The helper exports `/work` as one repository when it has a `.git` (layout 1, the names above), else **each direct directory of it that is a repository** (at most 32, a name of the closed agent shape, never a link) with files named `<agent>.work.bundle`, `<agent>.working-tree.diff`, `<agent>.untracked.tar`, the stash counts **summed** into `stashes`, and the list of agents in `repos` (one per line). The Bridge's reader accepts only a list of that shape (`TestTheReaderRefusesAListOfAgentsTheHelperCouldNotHaveWritten`). Files that sit in `/work` itself in layout 2 (outside every repository) are not kept.

**Not done here, by design:** the surfaces (slice 3); the reading of ignored files, the reflog and local git configuration, which 6.3 lists as not kept. **Limits:** the helper needs `git` in the template's image (an image without it ends the export with `workspace_storage`; the real-Docker image has it); an untracked file that changes while it is read ends the export; a work tree with more than the bound is refused, not cut.

## 7b. What slice 3 built (WS-DELETE-2, task #2049)

The two surfaces ask the one `wslife.Manager.Remove` and add nothing to it. **Never through Chat:** no MCP tool names either; the admin socket is the service user's own and the console's template needs an operator.

- **`cirak workspace delete <id> --ticket <ticket> [--yes] [--socket <path>]`** is the admin operation `workspace_remove` (the socket of `release-guard` and `cache clear`: the service user's, peer uid checked). It prints the closed text of section 3 (KEPT and LOST),
  asks for the workspace's ID typed again and sends the typed text as `confirm`; **the Bridge checks `confirm == workspace_id` too**, so that a hand-written request without it is refused (`INVALID_INPUT`) before the manager is asked. `--yes` takes the ID on
  the command line as the answer (for a script; the text is not printed). A typed ID that is not the workspace's, an empty line and a closed stdin all refuse with exit 1 and ask nothing. The answer is the closed code and reason of a workspace error only; the command says each
  closed word in a sentence. Bound: 50 minutes (`admin.WorkspaceRemoveTimeout`: the export's thirty and the delete's ten, with room). One `AUDIT` line `event=workspace_remove` (principal, ticket, workspace, outcome, closed reason) besides the manager's own transition lines.
- **The console**: the fourth template of the workspaces socket, `POST /workspaces/{id}/remove` (the gate's thirteenth), body exactly `{}`, the operator, the owner gate, the `workspace_action` line with `action=remove` (who, which workspace, template, outcome, closed reason).
  The workspace's page has a **Remove this workspace** part with the text of section 3 and a field for the workspace's ID; the button is disabled until the field holds the ID exactly (the script, `dashboard-workspaces.js`, 4081 of 4096 bytes), and a success goes to the list.
  The part is offered for a running workspace too (the removal stops it first, under the evidence of a stop) and is replaced by the command's line when `console.workspaces_socket` is off, or by a sentence when the daemon does not answer for the workspace.
  The Bridge runs the removal on a context a hanging-up browser cannot cancel. The console server's write timeout is 60 seconds and the gate gives a removal 55 minutes: **a removal that takes longer than the server's write timeout loses its answer in the browser**; the page then says "no answer, the removal may still be running: wait, then reload", and the list shows the result.
- Tests: `TestTheAdminSocketRemovesAWorkspaceOnATicketAndTheTypedID`, `TestTheAdminRemoveRefusesBeforeTheManagerIsAsked`, `TestTheDeleteCommandShowsTheTextAndRemovesOnlyOnTheTypedID`, `TestTheWorkspacesSocketRemovesAWorkspaceAndAuditsIt`, `TestTheRemoveTemplateReachesOnlyTheWorkspacesSocketAndIsAudited`,
  `TestTheRemoveButtonIsEnabledOnlyWhileTheExactIDIsTyped`, `TestThePageOfAWorkspaceShowsWhatARemovalKeepsAndLosesAndAFieldForTheID`.
- **The typed ID is checked by the Bridge (D145, FIX-2063):** the console sends `{"confirm":"<id>"}` for this template only (the other three keep `{}`); the gate and the socket both accept exactly that body (one key, once, equal to the workspace's ID in the path, nothing after it) and refuse anything else (`TestTheRemoveTemplateTakesOnlyTheWorkspacesOwnIDAsItsConfirmation`, `TestTheWorkspacesSocketRemovesAWorkspaceAndAuditsIt`). Slice 3 first sent `{}`; DQ-S3-1 is decided by D145.

## 7c. A removal never loses work (FIX-2063, review #2065 P2, P3-4)

- **A start during a removal.** `Manager.Remove` first asks the deleter, when it can (the Docker provider: `BeginRemoval`), to **mark the workspace as being removed**; the mark is held under the manager's lock until the removal ends, whatever it ends with. The provider's own `Start` and `Create` (which the ensurer and the console call without the manager) refuse a marked workspace with `workspace_busy`; a start that was already inside `Start` is waited for before the removal goes on (and the removal gives up with `workspace_busy` when its context ends first). Right before the delete the provider reads the daemon's `StartedAt` of each container: one started after the mark began, or a time that cannot be read, means **nothing is deleted** (`workspace_busy`). The timers' own delete has no mark and no such check. Tests: `TestAWorkspaceBeingRemovedIsNeitherStartedNorCreated`, `TestARemovalWaitsForAStartThatIsAlreadyInsideStart`, `TestAContainerStartedSinceTheRemovalBeganIsNeverDeleted`, `TestTheMarkIsTakenBeforeTheStopAndHeldUntilTheDeleteIsDone`, `TestTheMarkIsGivenBackWhateverTheRemovalEndsWith`; real-Docker: `TestRealDockerAStartDuringARemovalIsRefusedAndAFailedRemovalLeavesTheWorkspaceWhole`.
- **A crash.** The mark has a file `removing` in the workspace's state directory. At the next start of the Bridge, before the ensurer exists, `RecoverRemovals` **gives every such workspace back**: the file is removed, nothing is deleted, one `workspace_removal_given_back` line is written, and the page says "an earlier removal did not finish ... nothing was deleted" until the next removal. A removal that had already recorded the workspace dormant leaves it dormant, with its export; the person may remove it again (the export is made again: exports are never overwritten). Finishing an interrupted removal on its own is **not** done: a removal is a person's act (DQ-S3-2).
- **The page** says, before the ID is typed, the number of stashes (the lines of `.git/logs/refs/stash` of each repository, read without following a link, a hint; the export's own count is what a removal goes by), that changes inside a nested repository and special files are not exported, and the running or given-back note.

## 8. Slices

- **Slice 2: the export source.** (Built: section 7a.) A short-lived **helper container** from the template's image (as the cleaner of A12), the workspace's uid, no network, the root file system read-only, the work tree mounted
  **read-only**, a scratch directory writable under the workspace's cache, running a new `cirak-ws-run export` that runs git **inside the container, not on the host** (6.3, ADR-023 F1) with a closed
  environment: `core.hooksPath=/dev/null`, `core.fsmonitor=false`, no external diff or textconv, `safe.directory` for `/work` (D133); it writes the bundle of every branch, the diff, a tar of the untracked
  files and the stash count; the Bridge reads the scratch files (no link followed, bounded), adds the transcripts from `claude/`, and writes the export of 6.3. Tested against the fake daemon and real git.
- **Slice 3: the surfaces.** (Built: section 7b.) `cirak workspace delete <id>` (an admin-channel op: operator only, the confirmation text of section 3 and the id typed, or `--yes`), the console action "Kaldır" on the workspace
  page (operator role, a confirmation page with the text of section 3, the console socket's third template), the `workspace_action` audit line, the page's state after.
- Two reviews after each slice.

## 9. DESIGN-QUESTIONs

- **DQ-S3-2: should a removal an earlier Bridge left unfinished be finished at the next start, instead of given back?** Giving back is the safe default (nothing is lost, the person decides again); finishing would delete on the strength of a request from before a restart. *Recommendation:* keep giving back. Not decided here.

- **DQ-S3-1 (decided by D145, FIX-2063: yes): should the console's removal check the typed ID on the server too?** The CLI does (`confirm` in the admin request); the console's `{}` body does not. *Recommendation:* keep `{}` (every template of the socket has it, and the gate's tests pin it); if wanted, a body `{"confirm":"<id>"}` for this template only is a small change of the gate and the socket. Not decided here.

- **DQ-1: may a person remove a workspace whose export cannot be made?** (an export over the bound, stashes, a broken git) W6 and D67 Q2 say no: delete needs a verified export. A person with a full disk
  and a 5 GiB workspace of a throw-away experiment will want to. *Recommendation:* **no** in these slices; the person raises `artifact_max_bytes`, drops the stashes, or the maintainer decides a typed-confirmation
  removal without export as its own D-item (it would change D67 Q2).
- **DQ-R1977: may a recreated workspace of the same project or root reuse the removed workspace's id, host name and cookie scope?** A5 says never, and this record follows A5 (the generation above): it is implemented as the recommendation, **not decided here**; the maintainer (D19: names and cookie scopes are an exposure) may decide otherwise. *Recommendation:* no reuse.
- **DQ-2: should the timers (`dormant_after_days`, `delete_after_days`) ever be turned on?** They are inert today and stay inert (`Manual`). *Recommendation:* decide after a month of manual removals has shown what the export costs in disk.

**Limitations of this record:** nothing ran against a real daemon; the helper container's behaviour on a Mac or Windows daemon is not considered here (ADR-042); Docker's refusal to remove a container that is still
stopping, and a removal interrupted between the daemon's and the disk's steps, are the provider's existing behaviour (W6: the same call can be repeated).

## 7d. The export's closed corners (FIX-2082, review #2075)

- **Programs a repository names.** The helper reads every key of the repository's configuration (includes and worktree configuration followed, `git config --list --name-only`) and closes each whose variable name is on a CLOSED list of the names under which git reads a program (`clean`, `smudge`, `process`, `required`, `textconv`, `command`, `driver`, `helper`, `editor`, `askpass`, `sshcommand`, `fsmonitor`, `hookspath`, `packobjecthook`, `alternaterefscommand`, `gitproxy`, `external`, `uploadpack`, `receivepack` and the others of `programVars`), whatever the section or the subsection is called. The closings go in through `GIT_CONFIG_COUNT`/`GIT_CONFIG_KEY_n`/`GIT_CONFIG_VALUE_n`, which take a key as it is: a driver named `a=b` (or with a quote, a dot, a space) is closed like any other. A repository with more than 2048 such keys is **refused with the over-bound answer** (exit 3, the words "too many programs named", the Bridge's `over the bound`; tested at the edge, 2048 keys counting the export's own four), not the generic failure. **A canary** (review #2090 P3-1, #2133 P2-1): `GIT_CONFIG_COUNT` exists from git 2.31 and an older git ignores it in silence, which would leave every filter open; before the export trusts the closing, the helper asks the same git to read back one variable given the same way (`cirak.export-canary`) with **a value that is fresh and random for each question** (16 bytes from `crypto/rand`, hex), so that the repository's own configuration, which such a git would read instead, cannot know it and cannot answer it. When git does not read back that value, the export is **refused** (exit 4, "the git does not read the configuration overrides"; the Bridge answers `workspace_export_unverified`, nothing is removed). It is asked **for every repository**, because the helper's own `-c` keys (`core.hookspath`, `core.fsmonitor`, `core.pager`, `diff.external`) are always on the list of what is closed, so an old git exports **nothing**, not even a repository that names no program; and the images carry git 2.47. The bound of 2048 closed keys is **2048 in all, four of them the export's own**: a repository can name 2044. **A workspace whose own configuration git cannot read** (for example a valueless `filter.d.clean` that an attribute names: git dies before it reads any override) fails the export, closed, and so is **not removable until the person repairs that configuration** (review #2090 P3-3).
- **More repositories than the bound refuse the export.** Thirty-two repositories of `/work/<agent>` are exported; a thirty-third makes the helper exit with the over-bound code before anything is written. Nothing is left out in silence.
- **`artifact_max_bytes` bounds the scratch directory as a whole**, the sum of every repository's files, not each file alone.
