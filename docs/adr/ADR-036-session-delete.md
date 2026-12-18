# ADR-036: Session delete (permanently remove conversation sessions through Cirak)

Date: 2026-12-09. Status: **ACCEPTED (D65, 2026-12-10)**. This is a design document only. It writes no code and changes no default, and nothing in it is
enabled until its slices are merged; the maintainer answered section 10 in D65 (2026-12-10, issue #117, comment 7580092611). It was written for maintainer decision **D62**
(2026-12-09, issue #117, https://github.com/nevzatcirak/cirak/issues/117#issuecomment-7546797829). D62's words: "Cirak'a session silme de
ekleyelim, bu şekilde sürdürülebilir değil". In English: let us add session deletion to Cirak, it is not sustainable this way.

**Revision 1 (task #1019, after reviews #1010 A and #1011 C).** Status stays PROPOSED and the D62 scope is unchanged. The changes are:
- the tree read is named (O11, section 3.1), and it is said which guard applies to each child;
- the audit sink that can refuse is named (guard 11);
- the archive-first clock starts no earlier than delete was enabled for the root (guard 5, new Q6);
- the deletion is proved by a re-read, crash recovery and the overlay storage are described;
- the cap counts sessions, and what is not removed reaches the caller;
- `delete_min_archived_hours: 0` needs a second key, and the idle check has a time budget;
- the caller gets a way to learn the tree size.

**Revision 2 (task #1024, after re-review #1022 A).** Status stays PROPOSED; the D62 scope and Q1 to Q6 are unchanged. The changes are:
- `delete_preview` shows only the ids the caller could authorize, and runs under its own smaller budget (guard 6);
- the attempt writer's phase mapping and messages are named (guard 11);
- the failure behaviours are written down: an unusable `deleted.json`, a failed outcome line, and the process-wide latch;
- `NOT_FOUND` versus HTTP 404 is marked UNVERIFIED (O12);
- the tree read starts with the root's own read;
- it is said why children skip archive-first;
- the cap's consequence for trees larger than the hourly budget, and when units are charged.

**What D62 amends, and only that.** D62 amends the archive-only stance of ADR-022 for **conversation sessions only**. That stance is:
- section 7.4, recommendation (a), "delete stays an operator action";
- the "never deletes anything" wording of the archive tools.

Deleting a session never deletes:
- the working directory, repository files, Git data or worktrees;
- anything outside the harness's own session store.

The workers' "no delete" hard rule (WORKER BOOTSTRAP v2) is unchanged. Only the maintainer-approved Chat path may delete (section 6). Until a
slice of this ADR ships, cleanup uses `archive_session` (ADR-025), which is enabled on the live install.

**Evidence base.** Facts about Cirak cite `main` at `6e8fb8c`. Facts about the harnesses are static reading of public sources on 2026-12-09;
nothing was run against a live OpenCode, Claude Code or Bridge. Section 2 lists each fact with its source, and anything not settled by a source
is marked **UNVERIFIED**.

**Decision (D65, 2026-12-10, task #1049).** The maintainer accepted **all six recommendations** of section 10. The answers are written under each question
there. What they change in the slices:
- **S1 (OpenCode delete) is the slice to build**, with Chat `delete_session`, archive-first at least 24 hours, the typed confirmation, the per-hour cap and claude.ai per-call approval.
- **S2 (Claude Code delete) is not built** until Claude Code documents a per-session delete; `claudecode:` sessions are archived and age out under `cleanupPeriodDays` (Q2).
- **S3 has no console delete button and no auto-delete** (Q4); auto-archive stays opt-in. The clock of existing archives is `max(archived_at, delete_enabled_at(root))` (Q6 (a)).
- **Section 7 carries one amendment from ADR-038 Q2 (D67):** a provider-created workspace's storage may be removed by its own retention timer after a verified export.

## 1. Problem

The live console fills with dead sessions, and archive only hides them:
- failed runs;
- superseded worker sessions;
- a session stuck `unknown` (BUG-UNKNOWN-BUSY, #993).

ADR-025's archive is a Bridge overlay: reversible, and it never touches the native session. It keeps every byte of the native store and every
row of the native list. The maintainer wants the dead sessions **gone**. That is a destructive, irreversible native write, so it needs:
- its own mode, guards, cap and audit;
- an approval path that a prompt-injected Chat cannot complete alone;
- a precise statement of what is removed per harness and what never is.

## 2. Verified facts

### 2.1 OpenCode (server source at tag v1.19.6, commit `f4e363c8`)

`sst/opencode` now redirects to `anomalyco/opencode`. Paths are under
`https://github.com/anomalyco/opencode/blob/v1.19.6/packages/`. The live install runs OpenCode 1.19.6 (#993 report).

| # | Fact | Source | Quote (excerpt) | Status |
|---|---|---|---|---|
| O1 | `DELETE /session/:sessionID` exists | `opencode/src/server/routes/instance/httpapi/groups/session.ts` L29, L88, L215-225 | `remove: \`${root}/:sessionID\`` ... `HttpApiEndpoint.delete("remove", SessionPaths.remove, {` | VERIFIED |
| O2 | Its query is `directory` and `workspace` (routing only). Success is a JSON boolean; errors are 400 and 404 | same, and `.../middleware/workspace-routing.ts` L22-25 | `success: described(Schema.Boolean, "Successfully deleted session"), error: [HttpApiError.BadRequest, ApiNotFoundError]` | VERIFIED |
| O3 | The OpenAPI text says the removal is permanent | `groups/session.ts` L224 | "Delete a session and permanently remove all associated data, including messages and history." | VERIFIED |
| O4 | `remove` deletes the **whole child tree** recursively, cancels the session's running **background jobs**, publishes `session.deleted` and removes the event log | `opencode/src/session/session.ts` L606-627 | `for (const child of kids) { yield* remove(child.id) }` ... `events.publish(SessionV1.Event.Deleted` ... `yield* events.remove(sessionID)` | VERIFIED |
| O5 | The deleted event deletes the session row. Messages, parts, todos, inputs and the local share row go by database cascade | `core/src/session/projector.ts` L257-259; `core/src/session/sql.ts` L75, 89, 106; `core/src/database/schema.gen.ts` L236 | `db.delete(SessionTable).where(eq(SessionTable.id, ...))`; `.references(() => SessionTable.id, { onDelete: "cascade" })` | VERIFIED |
| O6 | `remove` touches no working directory, worktree, snapshot or file outside OpenCode's database | `session.ts` L606-627 | (by absence: no such call in `remove`) | VERIFIED by reading, not documented |
| O7 | `remove` does **not** abort a busy session's main prompt loop and does not refuse a busy session (only `cancelBackgroundJobs`) | same | (by absence) | VERIFIED by reading; runtime effect **UNVERIFIED** |
| O8 | There is no trash and no undelete. `archived` is a separate update field | `groups/session.ts` L55 | `archived: Schema.optional(Session.ArchivedTimestamp)` | VERIFIED |
| O9 | The current public docs describe a **different** route, `DELETE /api/session/{sessionID}` returning `204` "and its child sessions": a newer API line than 1.19.x | https://opencode.ai/docs/server/ | "Delete a session and its child sessions." ... `204` | VERIFIED; the docs' version is not pinned |
| O10 | Whether a remote share on opencode.ai is unpublished by delete | none | none | **UNVERIFIED** (no unshare call in `remove`) |
| O11 | `GET /session/:sessionID/children` lists the direct children. `remove` uses the same `children` helper, which selects by `parent_id` only: **no limit, no directory filter, no ordering**. The route takes only the routing query | `groups/session.ts` (path ``children: `${root}/:sessionID/children` ``, `HttpApiEndpoint.get("children", …, { query: WorkspaceRoutingQuery, success: … "List of children" })`); `session/session.ts` `Session.children` | `.where(and(eq(SessionTable.parent_id, parentID)))` | VERIFIED (read-only fetch 2026-12-09; line numbers approximate). **The route's description** ("child sessions that were forked from the specified parent") **does not match the code**: `fork` calls `createNext` without a `parentID`, so a fork is a new **root**; `parent_id` is set only through `create` with a `parentID` (the task/subagent path, not read). `children(parentID)` does not check that the parent exists: a missing parent gives `[]`, not an error |
| O12 | A missing session answers HTTP `404` on `GET /session/<id>` and `DELETE /session/<id>` | `groups/session.ts` names `ApiNotFoundError` in the error list; its HTTP status lives in `errors.ts`, which was not read | **UNVERIFIED.** The proof of guard 12 relies on it; S1 pins the status against the pinned version, and any other answer is `UNKNOWN_OUTCOME` |

### 2.2 Claude Code (live documentation, mentioning versions up to 2.1.339; the live install pins 2.1.333)

| # | Fact | Source | Quote (excerpt) | Status |
|---|---|---|---|---|
| C1 | Transcripts live at `~/.claude/projects/<project>/<session-id>.jsonl` | https://code.claude.com/docs/en/sessions | "stores transcripts as JSONL at `~/.claude/projects/<project>/<session-id>.jsonl`" | VERIFIED |
| C2 | There is **no per-session delete**. The supported deletion is `claude purge`, **per project** | https://code.claude.com/docs/en/sessions#delete-session-data | "To delete a project's transcripts and related state sooner, run `claude purge`" | VERIFIED |
| C3 | `purge` removes transcripts and auto memory, the per-session `tasks/`, `debug/` and `file-history/` entries, and matching `history.jsonl` lines | https://code.claude.com/docs/en/claude-directory#clear-local-data | "Transcripts and auto memory under `projects/`; Per-session `tasks/`, `debug/`, and `file-history/` entries; Matching prompt lines in `history.jsonl`" | VERIFIED |
| C4 | `claude rm` keeps the transcript | https://code.claude.com/docs/en/cli-reference | "The conversation transcript stays on your local machine, available through `claude --resume`" | VERIFIED |
| C5 | `cleanupPeriodDays` deletes transcripts and other application data after N days (default 30, minimum 1) | https://code.claude.com/docs/en/settings-reference#cleanupperioddays | "Set how many days Claude Code keeps session transcripts and other application data before deleting them ... Default: `30`" | VERIFIED |
| C6 | The Agent SDK has list, get, rename, tag and fork functions, and **no delete** | https://code.claude.com/docs/en/agent-sdk/typescript | (by absence) | VERIFIED by absence |
| C7 | A session's data is spread over its transcript, `projects/<project>/<session>/` (subagents, tool results, MCP tasks), `file-history/<session>/`, `uploads/<session>/`, `dev-mods/<session>/` and a per-session scratchpad under the temp directory | https://code.claude.com/docs/en/claude-directory#cleaned-up-automatically | `projects/<project>/<session>/subagents/` ... `file-history/<session>/` ... `uploads/<session>/` | VERIFIED |
| C8 | Deleting application data by hand is allowed **at directory level** ("any of the application-data paths above"). Removing one session's `.jsonl` alone is not documented | https://code.claude.com/docs/en/claude-directory | "You can also delete any of the application-data paths above yourself, apart from the state files to keep." | VERIFIED; single-session hand deletion **UNVERIFIED** |
| C9 | Whether `session-env/` and `shell-snapshots/` entries are keyed by session id | same | none | **UNVERIFIED** |

### 2.3 Cirak (main `6e8fb8c`)

- **Lifecycle modes** are `create`, `archive` and `onboard` (`internal/lifecycle/config.go:28-32`). `Authorize` accepts only create and
  archive (`internal/lifecycle/authz.go:141`).
- **Archive tools** (`internal/mcp/archive.go:199`):
  - they reserve the session guard, re-check the grant, and refuse unless the session is native idle, has no pending permission, no
    unfinished message and no running child (`archive.go:279-320`);
  - they share `archive_per_hour` (default 10, `config.go:38`).
- **Operator release:** a guard stuck on an `unknown` execution is released only by the operator, over the ADR-020 admin socket
  (`(*Manager).ReleaseGuard`).
- **Console:** GET-only, except ADR-033's one dedicated `POST /projects` route over its own socket (ADR-033 section 3, option c).

## 3. What delete means, per harness

### 3.1 OpenCode (slice S1)

- **The one native write:** `DELETE /session/<id>?directory=<the session's canonical directory>`, built by the Bridge from the admitted
  session, never from caller text.
- **Removed (O4, O5):**
  - the session record, its messages, parts, todos, inputs and local share row;
  - its event log;
  - its whole child tree.
- **Never touched (O6):**
  - the working directory and repository files;
  - Git data and worktrees;
  - snapshots;
  - any file outside OpenCode's database.
- **Child tree.** Because the native delete takes the whole tree, the Bridge treats the tree as the unit. It reads the tree **the
  way `remove` walks it** (O11):
  - **The read.** It starts with the root's own `GET /session/<id>`. A `NOT_FOUND` there ends the call as `NOT_FOUND`, and it
    always wins over the "tree of size 1" that `children` would return for a missing parent (O11). Then
    `GET /session/<id>/children?directory=<canonical>` for the root, and the same read for every child found,
    breadth first. `directory` is routing only (O2). The children relation itself has no directory or workspace filter and no
    limit, so a child in another project or directory is found exactly as `remove` would find it.
  - **Not reused:** the archive precondition's `client.List` tree (`GET /session`, default limit 100, own project only). It can miss
    a child that `remove` deletes.
  - **Bounds.** At most **200 nodes** and depth 16. A node seen twice (a cycle) also counts as over the bound. Every read is
    bounded by the idle-check budget (guard 3).
  - **Failure.** An unreadable, malformed or truncated answer, or a tree over a bound, refuses the call (`UPSTREAM_FAILURE` or
    `FORBIDDEN tree_too_large`) and nothing is written.
  - **Guards per node** (section 4):

    | Guard | Root | Every child |
    |---|---|---|
    | 1 mode | yes | yes, on the child's own canonical directory from its `Session.Info` |
    | 2 admission and ACL | yes | yes |
    | 3 idle | yes | yes |
    | 10 reservation | yes | yes |
    | 5 archive-first | yes | no |
    | 6 typed confirmation | yes | no; the children are covered by `confirm_tree_size` |

    **Why children skip archive-first.**
    - A child is a task or subagent session that the parent's run created (O11: only `create` with a `parentID` sets `parent_id`).
    - A **fork is a root**, not a child, so a session the human forked and uses on its own is never deleted with another session's
      tree.
    - A child is not an independent conversation that the maintainer archives on its own. Its parent's archive window (guard 5),
      together with `confirm_tree_size`, is the human look that covers it.
    - Should a pinned version start setting `parent_id` on forks, S1's pin of O11 fails and the per-child rule is revisited.

    A child under no delete-mode root, or with a static-ACL entry, refuses the whole tree (`FORBIDDEN child_outside_delete_root`
    or `static_acl_session`). Nothing is ever deleted partly.
  - **The last read.** The tree is read again under the reservation, immediately before the `DELETE`. Any difference from the
    confirmed tree (an added or removed id) refuses the call (`INVALID_INPUT tree_changed`).
- **API line.** The adapter pins the 1.19.x route (O1, O2). The newer `/api/session/{id}` route with `204` (O9) is a separate adapter change,
  made when the pinned OpenCode version moves. A route that answers anything but the pinned shape is `UPSTREAM_FAILURE`, never guessed.
- **What the Bridge keeps:**
  - its audit lines (never deleted);
  - its execution records in memory until they age out as today.
- **What reaches the caller.** The result lists what was **not** removed: `not_removed: ["snapshots", "logs", "remote_share_unverified"]`
  (O6, O10). The tool description and CONTRACTS say "removes the native session records and messages of the tree". They never say
  "all associated data", although the OpenAPI text O3 does.
- **What the Bridge drops:**
  - The overlay entry of the session (an archived marker of a session that no longer exists) gives way to a **tombstone**: the id
    and the deletion time, so the catalog never shows a stale archived row.
  - **Order.** The tombstone is written only after the deletion is **proved** (guard 12), never on `unknown`.
  - **Storage.** The overlay decoder is strict (`DisallowUnknownFields`, `formatVersion = 1`, `internal/overlay/overlay.go`). A new
    record kind in `overlay.json` would need a version bump, and an older binary would then refuse the file. A rollback would then
    fail closed on every archive call. The tombstones therefore go in a **separate file**, `deleted.json`, beside the overlay, with
    the same lock, atomic rename, fsync and bounds. The same file holds the per-root `delete_enabled_at` of guard 5. `overlay.json`
    stays version 1, so a rollback keeps archive working and only ignores the tombstones.
  - **`deleted.json` failure is fail-closed.**
    - Unreadable, corrupt, over its bounds, or not writable: every `delete_session` and `delete_preview` refuses. The answer is
      `UPSTREAM_FAILURE`, reason `delete_state_unavailable`, and no native read or write is made.
    - A missing `delete_enabled_at` is never treated as "long ago". A root with the `delete` mode but no stored time gets it
      written (now) at startup. If that write fails, the Bridge starts with delete refused for that root, and says so in
      `config check` and the health line.
    - Archive is unaffected.
    - A tombstone that cannot be written after a proved deletion still returns `deleted`. The session is gone, and the catalog no
      longer finds its native row. The failure is logged.

### 3.2 Claude Code (slice S2, conditional)

There is no supported way to delete **one** session (C2, C6). The supported routes are:
- per project (`claude purge`, C3);
- by age (`cleanupPeriodDays`, C5);
- by whole directory (C8).

Deleting one transcript plus the per-session directories of C7 by hand would rely on undocumented behaviour:
- C8: single-session hand deletion is not documented;
- C9: two directories are unverified;
- other references to the session are unknown, for example `history.jsonl` lines (C3).

*(Superseded: D75 item 3 asked for S2 now; it is built, section 9 S2.)* **Recommendation (Q2): S2 is not built until Claude Code documents a per-session delete.** Until then:
- a `claudecode:` session is cleaned up by `archive_session` (overlay);
- the store is bounded by the CLI's own `cleanupPeriodDays`;
- `delete_session` on a `claudecode:` id returns `FORBIDDEN` with the reason `claude_delete_unsupported`.

If the maintainer instead wants S2 now, section 9 lists what it would remove and the extra guards.

### 3.3 Never, for any harness

The Bridge never deletes:
- a directory, a repository, a Git ref, a worktree or a branch;
- a project registered by ADR-033;
- an audit line;
- the overlay journal;
- the history store of the Claude adapter;
- any file outside the harness's own session store.

There is no bulk form, no pattern and no "delete all".

## 4. Guards (all fail-closed, checked at call time and again under the reservation immediately before the write)

1. **Mode.** A new lifecycle mode **`delete`** per root (`lifecycle.ModeDelete`), separate from `archive`. Only a session whose canonical
   directory passes `Authorize(dir, ModeDelete)` (path, symlink, Git top level and identity rules of ADR-022 section 3.2) may be deleted.
2. **Admission.** Admitted sessions only. Refused:
   - a session admitted **only** by the static ACL (`CIRAK_ALLOWED_SESSIONS`, ADR-012);
   - a session outside every lifecycle root;
   - a static-ACL session is refused even when it also lies under a delete root (`FORBIDDEN`, `static_acl_session`). The ACL is the
     operator's immutable list, and Chat must not remove its entries.
3. **Idle tree.** For the session and every child of the tree:
   - native status idle or absent;
   - no Bridge execution `running`, `submitting`, `unknown` or holding a guard;
   - no pending permission;
   - no unfinished assistant message.

   Otherwise `SESSION_BUSY`. These are the archive preconditions (`archive.go:279-320`) applied to the whole tree, because the native delete
   does not abort a busy loop (O7).

   **Time budget.** The tree read and the per-node status, permission and history reads run under one **10 s** budget, with the status
   and permission lists read once per call, not once per node. A budget that runs out is `UPSTREAM_TIMEOUT`, and nothing is written.
4. **No force path in Chat.** A session stuck `unknown` is released first by the operator's `release_guard` (ADR-020, with its evidence
   rule), and only then does guard 3 pass. There is no `force` argument. The operator release is the evidence step a prompt-injected Chat
   cannot perform (Q3).
5. **Archived first (two-step).** The session must have been overlay-archived, and the clock must have run for at least
   **`delete_min_archived_hours`** (default **24**, range 1 to 720).
   - **The clock** starts at `max(archived_at, delete_enabled_at(root))`.
     - `delete_enabled_at` is the first time this Bridge ran with the `delete` mode on that root. It is stored in `deleted.json`
       (section 3.1) and never moves forward.
     - Sessions that were archived **before** delete existed (the live install's existing archives) therefore get the same window
       and the same human look as new ones. They do not become eligible the moment S1 ships (review #1010 finding 3).
     - The alternative, a separate `mark_for_delete` step instead of reusing `archive`, is Q6.
   - A session that is not archived, or whose clock has not run out, is refused (`FORBIDDEN`, `archive_first`) with the eligible time
     in the message.
   - **0 is not a value.** Disabling the window needs `delete_min_archived_hours: 0` **and** `delete_unsafe_no_archive_wait: true`.
     Either alone is a startup error. The window is the strongest control against injection: archive and delete are separate calls
     at least a day apart, and a human sees the archived session in the console in between (Q1).
6. **Typed confirmation.** The call carries both:
   - `confirm_session_id`, which must equal `session_id` byte for byte;
   - `confirm_tree_size`, which must equal the number of sessions the native tree holds right now (the session plus its children).

   A mismatch is `INVALID_INPUT` with no write. This guards against ID confusion and a stale catalog (the tree grew since Chat looked). It
   does **not** stop a Chat that reads the tree first (ADR-022 7.4(b)); guards 5 and 7 do that.

   **Where the caller learns the size** (review #1011 C P3-1). Today no tool exposes children or a tree size. S1 adds a read-only
   `delete_preview` object to `get_session`, present only for a session under a delete-mode root.

   **Scope (review #1022 A P2-1).** The `children` relation has no directory or ACL filter (O11), so the preview must not become a
   way to read beyond the caller's scope:
   - `child_ids` lists **only** the children this same call could authorize: under a lifecycle root the caller may read, and not
     outside its ACL scope. There are at most 200.
   - Every other child appears **only as a count**, `other_children: N`, with one generic reason, `blocked_by: "tree_not_deletable"`.
     It never carries an id, a directory, a per-id `child_outside_delete_root` or `static_acl_session`, or a title.
   - `tree_size` is the total (authorized plus other), because the confirmation needs it. A caller learns that hidden children
     exist and how many, nothing more.
   - The precise per-child reason is in the audit and the operator's logs only.

   **Its own, smaller budget.** The preview is a read on a read tool, so it is bounded below the delete:
   - at most **50 nodes** and depth 8;
   - **2 s**;
   - the status and permission lists read once.

   Over a bound or the time, the preview still answers `get_session`, with `delete_preview: {"state": "too_large_or_slow",
   "tree_size_at_least": N}`. There are no ids then, and a deletion of that tree must be confirmed from the delete's own refusal
   (`tree_too_large`) or not at all. A failed tree read gives `delete_preview: {"state": "unavailable"}`, and `get_session` itself
   never fails because of the preview.

   The other fields:
   - `eligible_at` (guard 5);
   - `blocked_by`: a closed reason, or absent.

   It is a hint, not a grant: the delete re-reads everything under its own, larger budget.
7. **Per-call approval.**
   - The tool carries the MCP annotation `destructiveHint: true`.
   - Its description and `docs/CONTRACTS.md` say to configure claude.ai's per-call approval for it, as for `reply_permission` (ADR-024).
   - The server cannot verify that a human approved: the result says `human_verified=false`, as ADR-024 does.
8. **Cap.** `delete_per_hour` counts **sessions removed** (the tree size), not calls: default **20**, range 1 to 200. It is counted per
   Bridge over a sliding hour like `archive_per_hour`, and separately from it. A call whose tree does not fit in what is left of the
   hour is `SESSION_LIMIT`, and nothing is written. One call therefore never removes more than the hourly budget, which bounds the
   damage a prompt-injected caller can do in an hour to 20 sessions by default, not 5 × 200.

   **Consequence.** At the default, a tree of **21 to 200 sessions can never be deleted**; it needs a raised `delete_per_hour` (up to
   200), an operator choice (Q5).

   **When units are charged:**
   - at the reservation, before the intent line, for the confirmed `tree_size`;
   - kept on `deleted` and on `UNKNOWN_OUTCOME`, because sessions may be gone;
   - given back on every refusal **before** the `DELETE` is sent: a guard, `tree_changed`, `audit_unavailable`, the budget.
9. **Read-only.** Under `CIRAK_READ_ONLY` the tool is not registered. A call is `FORBIDDEN`.
10. **Reservation and race.**
    - The Bridge reserves `busy[session]` (ADR-022 5.1) for the session and every child, re-checks guards 1 to 6, then writes.
    - A prompt arriving during the reservation gets `SESSION_BUSY`.
    - A native or human writer (a terminal `opencode` run) can still race the write: a child it adds between the last tree read and
      the `DELETE` is deleted unconfirmed. Unlike archive's residual (ADR-022 5.1), this one is **irreversible**. The last tree read
      is therefore the last step before the write (section 3.1), and guard 5 keeps such a race rare.
11. **Audit before the write.** One `event=session_delete phase=intent` line is written **before** the native call. Its fields:
    - `session_id`, `root_id`, `tree_size`, `archived_hours`, `key_hash`, `principal`;
    - `human_verified=false`.

    **The sink.** The lines go through the failure-reporting **attempt writer** of `internal/audit` (D15, ADR-024 4.2; the Mutation
    Gate writer of `reply_permission`), never `slog.Info`, which cannot report a failure (`internal/mcp/audit.go`).
    - The writer is synchronous, its error is checked, and it has a bound and the process-wide latch.
    - S1 adds a `session_delete` field set to it: no new journal record type; the same AUDIT-01 shape and journal.
    - **The writer is specific to permission replies today** (`internal/audit/attempt.go`): its phases are `attempt`, `result` and
      `refused`, its messages are "permission reply …", and its required fields and `crossCheck` are closed over the permission
      fields. S1 generalises it per `tool`: a message table and a required-field set for each tool. The permission-reply entries stay
      byte-identical, which a golden of today's lines pins.
    - **Phase mapping:**

      | This ADR | Writer phase | Message |
      |---|---|---|
      | intent (before the `DELETE`) | `attempt` | `session delete attempt` |
      | outcome (`deleted`, `unknown`) | `result` | `session delete result` |
      | a refusal before any intent line (a guard, `tree_changed`, the budget) | `refused` | `session delete refused` |

      `event=session_delete`, `tool=delete_session`.

    **If the intent line is not written** (a handler error, a deadline, the latch already set), no `DELETE` is sent. The answer is
    `UPSTREAM_FAILURE` with reason `audit_unavailable` (as `execution.AuditUnavailable()`), and the latch stays set until restart.

    After the call, one `phase=outcome` line records `deleted`, `refused` or `unknown` through the same writer. No title, no message
    text, no path.

    **If the outcome line fails** after the `DELETE` was sent, the result is still returned to the caller (`deleted` if proved, else
    `UNKNOWN_OUTCOME`): the sessions may be gone, and hiding that would be worse. The latch is set, and the intent line without an
    outcome is the journal's record (guard 12, a crash).

    **The latch is process-wide.** A delete whose audit write fails or times out also disables `reply_permission` until restart, and
    a failed permission-reply write disables `delete_session` the same way (one journal, one latch, ADR-024 4.2 step 9). This is
    intended: an unavailable journal stops every audited native mutation. CONTRACTS says so for both tools.
12. **One write, never retried, and the result proved.**
    - **One write.** Exactly one `DELETE`. A timeout or lost response is `UNKNOWN_OUTCOME`, never retried. The same idempotency key
      returns the recorded outcome.
    - **The response is not the proof.** `remove` logs a failing child and goes on, and the route's success type is a bare boolean
      (O1, O4).
      - After the `DELETE`, the Bridge reads `GET /session/<id>` for the root and every node of the confirmed tree. The outcome is
        `deleted` only when **every** read is `NOT_FOUND`.
      - Any node still present, or a read that fails, is `UNKNOWN_OUTCOME` with the count still present.
      - A `false` body is `UNKNOWN_OUTCOME`.
      - A native `404` on the `DELETE` after the pre-read found the session is `UNKNOWN_OUTCOME` (a racing delete, or a route that
        moved, O9), never success.
    - **A crash.** The crash signature is a `phase=intent` line with no `phase=outcome`.
      - The idempotency record is memory only, so after a restart the same key is a new request: the guards run again.
      - A pre-read that finds the root `NOT_FOUND` answers `NOT_FOUND` ("already deleted or never existed; see the audit"). It never
        sends a second `DELETE` for a gone session; a repeated `DELETE` of the same id would be harmless anyway.
      - A crash between the proof and the tombstone leaves no tombstone. The next catalog read simply does not find the native row.
      - The **operator** reconciles an intent without an outcome from the journal. The Bridge never replays it.

## 5. The tool

```
delete_session {
  session_id:          "opencode:ses_..."      (required)
  confirm_session_id:  "opencode:ses_..."      (required, must equal session_id)
  confirm_tree_size:   <integer 1..200>        (required, must equal the live tree size)
  idempotency_key:     8..128 bytes            (required)
}
-> { session_id, deleted: true, tree_size, root, not_removed: ["snapshots","logs","remote_share_unverified"],
     human_verified: false, replay? }
```

- **Not accepted:** a title, a pattern, a list, `force`, a directory or a harness override. The schema rejects any other property.
- **Errors:**
  - `INVALID_INPUT`: a confirmation mismatch, `tree_changed`;
  - `FORBIDDEN`: mode, ACL, archive-first, read-only, Claude, `tree_too_large`, `child_outside_delete_root`;
  - `SESSION_BUSY`, `SESSION_LIMIT`, `NOT_FOUND`;
  - `UNKNOWN_OUTCOME`;
  - `UPSTREAM_FAILURE`, including `audit_unavailable`;
  - `UPSTREAM_TIMEOUT`: the idle-check budget ran out.
- **Cache and catalog.** A deleted session leaves `list_catalog`, `list_sessions` and the console on the next read: the native row is gone,
  and the tombstone hides any cached copy.

## 6. Who may call it

| Caller | Recommendation |
|---|---|
| **Chat** (`delete_session` MCP tool) | **Yes**, behind every guard of section 4. The maintainer configures claude.ai per-call approval for this tool (recommended, documented, not enforceable by the server) |
| **Console button** | **No** in S1 to S3. The console is GET-only except ADR-033's one dedicated `POST` over its own socket. A delete button would extend that exception to a destructive route, with its own CSRF, Origin and socket design. If the maintainer wants it later, it is a separate ADR-031/ADR-033 amendment (Q4) |
| **Operator CLI** (`cirak session delete` over the ADR-020 admin socket) | Not in this ADR. It would be an ADR-020 amendment (ADR-022 7.4(a)). The operator can already delete natively in OpenCode |
| **Workers** (A, B, C, OpenCode workers) | **Never.** Their hard rule stays. This is procedural: the Bridge cannot tell a worker's MCP call from Chat's when both hold the same bearer, and on the shared OS user (ADR-035 Q10) a worker could read it. The technical controls are guards 5 to 8, which bind every caller. A per-caller token is a follow-up, outside this ADR |

## 7. Retention (optional, slice S3)

- **Auto-archive, never auto-delete.** An opt-in `lifecycle.auto_archive_idle_days` (default **off**; recommended **14** when enabled) lets
  the Bridge overlay-archive a session idle that long:
  - under an `archive`-mode root;
  - with the archive preconditions;
  - counted against `archive_per_hour`;
  - one audit line each.
- **Deletion is always an explicit `delete_session` call.** Auto-archive only starts the 24-hour clock of guard 5. No timer deletes anything.
- **Claude Code** keeps its own `cleanupPeriodDays` (C5). The operator chooses it; the Bridge does not change the user's settings.

**Amendment (D67, ADR-038 Q2, 2026-12-10).** "No timer deletes anything" holds for native sessions. For a **provider-created workspace** (ADR-038, never host mode) the
workspace's storage may be removed by its retention timer after export: only after a verified export receipt, with exports never deleted, default off (30 days when on),
and an auto-archive of a dormant workspace is likewise opt-in (`dormant_after_days` off unless the operator sets it, 14 recommended). Native per-session delete stays an explicit `delete_session` call.

## 8. Threat model

| Threat | Mitigation |
|---|---|
| Prompt-injected Chat deletes sessions | archive-first at least 24 h, with the clock starting no earlier than delete was enabled for the root, so existing archives get the same window (guard 5, two separate calls a day apart, visible in the console); per-call approval with `destructiveHint` (guard 7); `delete_per_hour` 20 **sessions** (guard 8); one session tree per call, no bulk; audit before the write, through a writer that can refuse. **Residual:** a Chat with no per-call approval configured can delete up to 20 eligible sessions an hour. Accepted only with Q1 |
| Wrong session deleted (ID confusion, a stale catalog, a reused title) | `confirm_session_id` byte-equal, `confirm_tree_size` live; the id is canonical (`opencode:ses_...`), never a title; the pre-read re-resolves the directory under the reservation |
| A race with a new prompt | `busy[session]` reservation over the tree (guard 10); idle tree and the tree itself re-read under it, as the last step before the write. **Residual, irreversible:** a native writer outside the Bridge that adds a child after that read |
| A child the Bridge never saw (another project, past a list limit) | the tree is read through the `children` relation `remove` itself uses (O11), with a hard bound, never through `GET /session` |
| A crash during the delete | intent line without outcome is the signature; no replay; the deletion is proved by `NOT_FOUND` re-reads; the operator reconciles |
| Losing transcripts the maintainer wanted | archive-first window; the overlay archive stays the default cleanup; delete is never automatic (section 7); the audit keeps who, when and which id (not the content) |
| A child session deleted silently with its parent (O4) | tree size in the confirmation (learned from `get_session` `delete_preview`); every child must pass guards 1, 2 and 3; the outcome line records `tree_size` |
| Deleting outside the session store | the Bridge sends only the native `DELETE` (O6); no filesystem call; Claude S2 not built (section 3.2) |
| A stuck `unknown` session used to force a delete | no force path; operator `release_guard` first (guard 4) |
| Native API drift (1.19.x versus `/api/session`, O9) | pinned route and response shape; anything else is `UPSTREAM_FAILURE`; a `404` after a positive pre-read is `UNKNOWN_OUTCOME` |
| Log flooding or probing by refused calls | one outcome line per call; refusals before any native read |
| Same-UID attacker | out of scope (ADR-020 trust boundary) |

## 9. Slices

Each slice: RED first (the run shown in the PR), then GREEN; fake OpenCode server only, temp trees, no network; gates as in the task template.

### S1: OpenCode delete

**Code:**
- `ModeDelete`;
- `delete_min_archived_hours` (with `delete_unsafe_no_archive_wait`) and `delete_per_hour` in the lifecycle config;
- `opencode.Client.DeleteSession(ctx, id, directory)` (pinned route, boolean body) and `opencode.Client.Children(ctx, id, directory)`;
- the bounded tree read;
- `deleted.json` (tombstones and `delete_enabled_at`);
- the `session_delete` field set of the `internal/audit` attempt writer;
- the `get_session` `delete_preview`;
- the `delete_session` tool (guards 1 to 12).
- CONTRACTS also repeats the worker residual of section 6 (same bearer, shared OS user; review #1011 C P3-2).

**RED tests:**
- a session under a root without `delete` mode gives `FORBIDDEN` and zero `DELETE` requests;
- a static-ACL session gives `FORBIDDEN` `static_acl_session`, even under a delete root;
- not archived, or archived less than 24 h before on a fake clock, gives `FORBIDDEN` `archive_first`, with no write;
- a confirmation mismatch (id, or tree size after a child was added between list and call) gives `INVALID_INPUT`, with no write;
- busy native status, a pending permission, an unfinished message, a running child or a held guard (`unknown`) gives `SESSION_BUSY`;
- after the operator releases the guard, the same call succeeds;
- the happy path makes exactly one `DELETE /session/<id>?directory=<canonical>`, then:
  - the intent audit line precedes it;
  - the outcome line follows it;
  - the overlay holds a tombstone;
  - the catalog no longer lists the session;
- a timeout gives `UNKNOWN_OUTCOME`, never a second `DELETE`; the same key replays the outcome;
- a `404` on the `DELETE` after a positive pre-read gives `UNKNOWN_OUTCOME`;
- the 6th call in an hour gives `SESSION_LIMIT`;
- read-only mode gives no tool, and the call is `FORBIDDEN`;
- the audit never carries a title, a path or message text;
- a `claudecode:` id gives `FORBIDDEN` `claude_delete_unsupported`;
- **tree read:**
  - a child returned only by `/children` (not by `GET /session`, or past 100 entries) is found, counted and checked;
  - a tree of 201 nodes, or a cycle, gives `FORBIDDEN tree_too_large`;
  - an unreadable `/children` gives no write;
  - a child under a root without `delete` mode refuses the whole tree;
  - a child added between the confirmation and the last read gives `INVALID_INPUT tree_changed`;
- **audit sink:** a failing or latched attempt writer gives `UPSTREAM_FAILURE audit_unavailable` and zero `DELETE`s;
- **proof:**
  - a `true` body with a child still listed gives `UNKNOWN_OUTCOME` and no tombstone;
  - a `false` body gives `UNKNOWN_OUTCOME`;
  - the tombstone is written only after every re-read is `NOT_FOUND`;
- **existing archives:** a session archived before `delete_enabled_at` is refused until 24 h after it;
- `delete_min_archived_hours: 0` without the second key is a startup error;
- **cap:** a 15-session tree after 10 sessions this hour gives `SESSION_LIMIT`;
- the idle-check budget running out gives `UPSTREAM_TIMEOUT`, with no write;
- `overlay.json` stays version 1 after a delete (a rollback reads it);
- **preview scope:** a child outside the caller's roots or ACL is only counted (`other_children`), never listed, and no per-id reason
  leaks; a 51-node tree or a 2 s fake-clock overrun gives `too_large_or_slow` and `get_session` still succeeds;
- **`deleted.json`:** corrupt or unwritable refuses every delete and preview, with zero native calls; a missing `delete_enabled_at` is
  never "long ago";
- **outcome line:** a write failure after the `DELETE` still returns the result and sets the latch; a latched writer also refuses a
  `reply_permission` (and the reverse);
- **root read:** a root `NOT_FOUND` wins over an empty `children` answer;
- **cap units:** given back on a refusal before the write, kept on `unknown`;
- the permission-reply writer lines are byte-identical after the generalisation.

**Mutants:**
- the mode check dropped;
- the ACL refusal dropped;
- archive-first skipped;
- the tree-size confirmation ignored;
- a child's busy state ignored;
- a retry after a timeout;
- the audit written after the write;
- `404` treated as success;
- the cap not charged, or charged per call instead of per session;
- the tree read through `client.List`;
- the per-child mode check dropped;
- the last tree read skipped;
- `slog.Info` instead of the attempt writer;
- the `DELETE` response trusted without the `NOT_FOUND` re-reads;
- the tombstone written on `unknown`;
- the clock started at `archived_at` alone;
- the preview listing an unauthorized child id;
- `deleted.json` read errors treated as an empty file;
- the outcome-line error returned instead of the result;
- the cap unit not given back on a pre-write refusal.

**As built (S1, task #1069).** S1 is implemented as written above, against a fake OpenCode 1.19.x server only (no live OpenCode, no
live Bridge). Choices the record left open, written down here:
- `root_id` in the audit lines is the index of the root in the lifecycle configuration; `key_hash` is the first 8 bytes of the
  idempotency key's SHA-256, in hex.
- The tree is read through the root's own directory routing (`directory` is routing only, O2), for every child.
- `deleted.json` keeps at most 512 tombstones, the oldest dropped first: a tombstone only hides a stale copy of a session whose native
  row is already gone. Its file bound is 256 KiB.
- The delete mode without `CIRAK_OVERLAY_DIR` is a startup error (delete is archive-first). A `delete_enabled_at` that cannot be
  recorded at startup leaves every delete refused and the startup summary says so; `cirak config check` does not open the overlay and
  does not report it.
- `delete_preview` is declared in the session output schema shared by `get_session`, `list_sessions` and `find_sessions`; only
  `get_session` sets it.
- Disk space: the native delete frees pages inside `opencode.db`; the file shrinks only after an operator window with OpenCode
  stopped (`PRAGMA wal_checkpoint(TRUNCATE); VACUUM;`), which the Bridge never runs. A freed-bytes report and a `doctor` warning on
  the database's size or freelist need a database read the Bridge does not have: follow-up slices for the maintainer (review #1079
  F3, F4), not S1. F4 is built by task #1090: `cirak doctor` and the console Health page warn above 2 GiB or 25 % free pages and refuse a data directory others can read (CONTRACTS, `cirak doctor`).
- Every refusal before the intent line writes one `phase=refused` line, after the guard that refused (so a refusal before any native
  read makes no native read).
- The two live shapes of PR #1005 (comment 7556060585) get no path of their own: this record resolves them through guards 1 and 3, so a
  non-Git directory is `FORBIDDEN non_git` and an unfinished native message is `SESSION_BUSY`, as for archive. Cleaning them up through
  Chat would need a maintainer decision (an open question in the S1 report).

### S2: Claude Code delete (BUILT, task #1222: D75 item 3 reversed D65 Q2; D77 opened the overlay first, ADR-025 A1)

- **Would remove, per documented paths (C1, C7):**
  - the transcript;
  - `projects/<project>/<uuid>/`;
  - `file-history/<uuid>/`;
  - `uploads/<uuid>/`;
  - `dev-mods/<uuid>/`.
- **Mechanism:** fd-relative `unlinkat` under the admitted chain (ADR-021 A1 Recheck), never following a symlink.
- **Guards:** S1's, plus no live `claude` process for the uuid (ADR-035 section 4 single-writer scan).
- **UNVERIFIED items (C8, C9)** are listed in the tool result as "not removed".
- **RED tests:** a symlinked component is refused; nothing outside `~/.claude` is touched (recorded-unlink sentinel); a live holder is
  refused.

**As built (task #1222, D75 item 3, D77).** Built as specified above, on top of ADR-025 A1 (the `claudecode:<uuid>` overlay entry, so
archive-first applies):
- **Removal** (`internal/claudewire/remove_unix.go`, `unix` only; elsewhere `claude_delete_unsupported`). It opens "/" and every component
  down to `projects/<name>` with `openat(O_NOFOLLOW|O_DIRECTORY)`, each with the device and inode the admission recorded (a symlink in the
  chain is refused, a changed one is `ErrChainChanged`). It verifies the transcript's identity, resolves the four directory targets
  fd-relative (a symlinked or wrong-type target or parent, or another device, refuses) and walks them within 20000 entries and depth 32,
  all before the first unlink (`CheckRemoval` is that half alone). It then empties each directory (subdirectories opened `O_NOFOLLOW` on the
  same device; any other entry unlinked, never followed), removes it, removes the transcript last, and reads every target again for the
  proof. The proof covers the targets found at check time: a store directory created for this session after the check is neither removed
  nor counted (the scan and the reservation keep that window small). **Follow-up (task #1273, reviews #1257/#1265 P3):** a directory the
  service user cannot write and search (a target, a subdirectory, a store directory or the project directory holding the transcript) is
  refused before the first unlink (`store_component_unsafe`) instead of failing half-way; the removal keeps the walk's bounds on its own,
  so a tree that grew after the check stops it (the tool's `UNKNOWN_OUTCOME`, never retried) and the transcript stays; directories are read in chunks of 256 and
  never past the remaining budget; and the device checks read the stat through a seam, so each (store directory, target, a mount found by
  the walk, a mount that appears before the removal reaches it) is refused in a unit test. The claudecode pure core keeps its import rule: it exposes the chain read-only (`Admitted.Chain`, `ConfigRoot`) and the error
  values; the `x/sys/unix` code lives in `claudewire`.
- **Tool** (`internal/mcp/delete_claude.go`): the guards of the CONTRACTS entry (S1's as they apply to a session with no child, the session
  admitted by root, `confirm_tree_size` 1, the Claude executor's lifecycle reservation, the single-writer scan with `found` ->
  `SESSION_BUSY` `interactive_holder` and anything but `none` -> `FORBIDDEN` `holder_scan_unknown`, the removal's check
  `store_component_unsafe` / `tree_too_large`), the re-check under the reservation, the intent line, one removal never retried, the
  proof, the tombstone. The idempotency record and the audit lines are S1's; the delete audit's `session_id` shape takes the canonical
  Claude id. `get_session` carries the preview.
- **Not removed** (`not_removed`): `session-env`, `shell-snapshots` (C9), `history.jsonl` lines (C3), the temp-directory scratchpad (C7)
  and `single_session_hand_delete_unverified` (C8).
- **Tests** (a real temporary HOME for the removal, fakes for the tool): the five targets removed and the other session, the unverified
  paths, a sentinel outside the configuration directory and the repository kept; every recorded unlink under the configuration directory;
  the transcript last; a symlinked target, a symlinked parent, a symlinked `projects/<name>/<uuid>/` and a file in place of a directory
  each refused before any unlink, the symlink's target untouched; a symlink entry inside a session directory unlinked, not followed; a
  changed chain refused; the depth bound; the tool's happy path (scans, checks, intent line, removal, result line, in that order) and
  replay; each guard (a holder without its pid, an unknown scan, a Bridge run, a tree size other than 1, an unsafe or changed store, the
  bound, read-only, the static ACL, no admission, a latched writer, an adapter without the removal, archive-first, a root without the delete
  mode); each re-check under the reservation; an unproved removal `UNKNOWN_OUTCOME`; the preview. **Live behaviour UNVERIFIED** (C8:
  single-session hand deletion is not documented by Claude Code).

### S3: Retention and the console

- `auto_archive_idle_days` (section 7), with fake-clock tests: archive happens; delete never does.
- No console delete action (D65 Q4 answered no); it would need its own ADR amendment.

**As built (S3, task #1132).** Built against a fake OpenCode server and a fake clock only (no live OpenCode, no live Bridge). The
lifecycle key is `auto_archive_idle_days` at the top level of the lifecycle file (section 7 writes it `lifecycle.auto_archive_idle_days`):
- **Off unless set.** Absent is off; set, it is 1 to 365 days (section 7 names no bound: DESIGN-QUESTION of task #1132); `0`, a fraction or
  a string is a startup error, and so is the key with no root that grants the `archive` mode, or without `CIRAK_OVERLAY_DIR`.
  `cirak config check` shares the validator. There is no auto-delete key: the strict key check refuses one.
- **Who runs it.** The process that holds the overlay write lock (the one with the archive tools), never a read-only ingress. One pass at a
  time: a minute after the start, then hourly. The startup summary names the setting.
- **What a pass does.** One scoped native read per `archive`-mode root; a candidate is a **top-level** session listed under that root,
  admitted by the static ACL, whose native `time.updated` is at least the threshold old (a session without a usable time is never
  idle), that is not archived yet and that no operator unarchived since its last native update. Candidates are archived the most idle first, each through `archive_session`'s own call path:
  the lifecycle authorization (a non-Git directory is `FORBIDDEN non_git`), the reservation, the preconditions (busy, a pending permission,
  an unfinished native message or a running child is `SESSION_BUSY`; an unreadable state refuses), `archive_per_hour` (one hourly budget
  with the manual tools; `SESSION_LIMIT` ends the pass), the pre-write re-check and the one overlay write. A root whose list cannot be read
  completely (an error, or a list over the 1000-session window) is skipped for that pass.
- **Audit.** Each call writes the same `session_archive` line as a manual archive, plus `trigger: auto_archive_idle`, with the principal
  `bridge:auto_archive` (also the overlay entry's principal). A pass that found candidates writes one `auto-archive pass` summary line
  (counts only).
- **An operator's unarchive sticks (review #1136 P2; a planner decision of task #1137, reversible: maintainer question DQ6).**
  `unarchive_session` of an archived session first records, in `unarchived.json` beside `overlay.json` (same lock, private temporary
  file, fsync, rename; at most 1024 records, the oldest dropped first), the session's native `time.updated` at that moment (or the
  Bridge's clock when the native has none). A pass skips that session while its native `time.updated` is not after the recorded value:
  once the session is used again and then idle for the threshold, it is archived again. A record that cannot be written refuses the
  unarchive with the session still archived; a record that cannot be read stops the pass (nothing archived). The record is a label that
  can only make the pass archive less; `overlay.json` keeps format version 1. A record dropped by the bound lets the pass archive that
  session again.
- **Never removes.** No native write of any kind: the proof is behavioural (a counting fake sees zero `DELETE` and zero native writes
  over 48 simulated days). An AST test on `autoarchive.go` is a **tripwire** against an obvious edit (it refuses any identifier or literal
  containing "delete" in that one file), not a proof: a removal hidden in a helper of another file would pass it and be caught by the
  counting fake (review #1136 P3-2). The archive only starts guard 5's clock; removal stays an explicit `delete_session` call.
- **Not built:** no console action (D65 Q4); no per-root setting; a child session is never a candidate on its own (DESIGN-QUESTION of
  task #1132).

## 10. Maintainer questions (with recommendations)

1. **Q1, the Chat path.** Offer `delete_session` to Chat with archive-first at least 24 h (`delete_min_archived_hours`), the typed
   confirmation, `delete_per_hour` 5 and claude.ai per-call approval configured by the maintainer. **Recommendation: yes, with all four.**
   Disabling the window needs both `delete_min_archived_hours: 0` and `delete_unsafe_no_archive_wait: true`, and the release notes warn
   that it removes the main injection control.
   **Decided (D65, 2026-12-10): yes, with all four** (archive-first at least 24 h through `delete_min_archived_hours`, the typed confirmation, the per-hour cap, claude.ai per-call approval).
   D65 words the cap as "`delete_per_hour` 5 (Q5 later default 20 counts sessions — the ADR's Q5 numbers stand as written)". The record carries two figures (Q1's wording says 5, Q5 and guard 8 say 20 sessions an hour); D65's own note says Q5's numbers stand, so S1 implements **20 sessions an hour** unless the maintainer says otherwise.
2. **Q2, Claude Code.** Claude Code has no supported per-session delete. **Recommendation: do not build S2 until Claude Code documents one.**
   `claudecode:` sessions are archived (overlay) and age out under the CLI's `cleanupPeriodDays`. The alternative is to build S2 now on the
   documented per-session paths, with the UNVERIFIED items listed.
   **Decided (D65, 2026-12-10): no S2** until Claude Code documents a per-session delete (archive plus `cleanupPeriodDays` meanwhile).
3. **Q3, sessions stuck `unknown`.** **Recommendation: no force path in Chat.** The operator runs `release_guard` (ADR-020) first, then the
   normal delete.
   **Decided (D65, 2026-12-10): no force path in Chat**; the operator runs `release_guard` first.
4. **Q4, console and retention.** **Recommendation:**
   - no console delete button;
   - auto-archive off by default, opt-in at 14 days;
   - never auto-delete.
   **Decided (D65, 2026-12-10): as recommended**: no console delete button, auto-archive off by default and opt-in at 14 days, never auto-delete.
5. **Q5, defaults and the child tree.** **Recommendation:**
   - `delete_per_hour` counts sessions: 20;
   - the native child tree is deleted with its parent only when every child passes guards 1, 2 and 3 and the confirmation names the
     tree size;
   - a tree larger than 200 sessions, or larger than what is left of the hour, is refused.
   **Decided (D65, 2026-12-10): as written** (the child-tree rules and the numbers of this question stand).
6. **Q6, existing archives (review #1010 finding 3).** Options:
   - **(a)** start the clock at `max(archived_at, delete_enabled_at(root))`, with `delete_enabled_at` stored once in `deleted.json`;
   - **(b)** a separate `mark_for_delete` step, with its own clock, instead of reusing `archive`. It is more explicit, but it is one
     more tool, with its own audit and storage.

   **Recommendation: (a).** It gives the existing archives the same window with no new tool, and keeps "archive" as the one
   human-visible step.
   **Decided (D65, 2026-12-10): (a)**: the clock is `max(archived_at, delete_enabled_at(root))`, `delete_enabled_at` stored once in `deleted.json`.

## 11. Consequences and limitations of this record

- Nothing was run against a live OpenCode or Claude Code. The OpenCode facts are static source reading of v1.19.6. O7's runtime effect and
  O10 are unverified, and S1's guards do not depend on them.
- The docs route of O9 shows the native API is moving. S1 pins 1.19.x, and a version move is its own adapter task.
- Deletion is irreversible (O3, O8). The archive-first window is the only undo window, and the overlay archive stays the default cleanup.
- ADR-022 section 7.4's recommendation (a) is superseded for Chat by D62, and only under the guards above. The operator admin socket stays
  release-only.
