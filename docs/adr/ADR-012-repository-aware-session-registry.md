# ADR-012 — Repository-Aware Session Registry

Date: 2026-10-25. Status: proposed for H4-A review; implemented on feature branch,
not deployed. Preserves accepted ADR-010 and ADR-011.
Session state semantics accepted by maintainer 2026-11-04 (option b, Bridge guard
overlay); remainder of ADR-012 stays proposed.

> **Amended by ADR-029 A1 (D39, 2026-11-30)**, see "Amendment A1" at the end: the registry is derived from the operator
> session ACL **when `acl.sessions` is present**; when it is absent it is derived from the live directories under the
> allowed roots. Nothing else in this ADR changes.

## Decision

Use a stateless, read-through registry derived exclusively from the immutable
operator session ACL. Revalidate each native session ID and canonical directory
before inspecting local Git metadata. No mutable selected session, filesystem
crawl, repository registration, ACL expansion or database. Four read-only tools
are justified: repository listing and lookup, filtered session selection, and
native capabilities. Existing seven tools and mutation semantics remain.

| Identity | Encoding and scope |
| --- | --- |
| Repository | `repo:` + SHA-256(hostname, canonical Git common directory), NUL-delimited |
| Workspace | `workspace:` + SHA-256(repository ID, canonical worktree root, canonical Git directory) |
| Harness instance | `harness:` + SHA-256(configured loopback endpoint); endpoint identity only |
| Session | Existing `opencode:<native-id>` contract; scoped to this configured harness |
| Execution | Existing process-local execution ID and pinned native session/message/workspace |
| Parent relationship | Native `parentID`, exposed as session ID only after independent parent authorization |

Different worktrees share repository identity and retain distinct workspace IDs.
Independent clones remain distinct even if their remotes and commits match.
Remote URL is deliberately omitted: optional identity evidence is unnecessary
here and can contain credentials. Branch and HEAD are observations, not identity.
Git common-directory path changes or hostname changes change repository identity;
path reuse can reuse identity. These are local storage locators, not persistent
UUIDs or proof of ownership. Endpoint aliases may produce different harness IDs;
process replacement at the same endpoint retains the ID. Multi-harness aggregation
requires a future versioned instance-qualified session ID; do not reinterpret the
seven-tool contract or claim current IDs are unique across arbitrary servers.

Non-Git sessions remain visible without fabricated repository/workspace metadata.
An OpenCode `projectID` such as `global` is retained as native metadata and is not
a Git repository identity. Git root, common directory and worktree Git directory
must all independently fall inside operator-approved roots before being exposed.
A linked worktree whose common directory is outside those roots has no repository
metadata. A future
metadata-only storage grant must be distinct from mutation/workspace grants; it
is proposed below and is not enabled in H4-A.

## Bounds and security

`find_sessions`: ID-sorted, exact repository/workspace/parent filters, limit default
50, maximum 200; offset 0–1000; optional next_offset. ACL maximum 1000 for new
registry tools; total discovery deadline 10s. Repository lists deduplicate these
bounded authorized results. Offset pagination is a fresh view, not a snapshot:
concurrent native metadata changes may reorder membership. Errors do not silently
return partial discovery. Old list_sessions retains its original no-input shape.

Review correction (2026-10-25): Git subprocesses are removed. Sanitizing Git's
environment did not prevent repository-local config/includes and storage-pointer
reads before authorization. Inspect only the files-backend layout: .git pointer,
commondir, HEAD, direct loose ref or packed-refs. No config (including remote URLs),
objects, hooks, filters, includes, Git environment or external program is consulted.
Unsupported/reftable/bare layouts and unsafe storage yield absent metadata.

Storage paths are checked against the existing session/root ACL before opening;
Go os.Root handles confine subsequent reads during component replacement races.
Approved root inode/device identity is captured by policy construction and
rechecked on open. Observed symlink components are rejected; Linux file opens
use no-follow/nonblocking and require regular, singly linked files. Reads are
bounded to 4 KiB for pointers/HEAD/loose refs, 1 MiB for packed-refs, 128 ancestor
steps and a cooperative 2s inspection context. Identity/size/mtime rechecks detect
observed replacement. This is not an atomic filesystem snapshot or protection
against privileged mount changes; OS least-privilege confinement is still needed.
Blocked filesystem syscalls cannot be interrupted by a context deadline. Other
platforms leave repository metadata unavailable rather than using a weaker reader.

Repository and workspace display_name and workspace branch are optional,
printable and limited to 128 Unicode characters. HEAD is validated 40/64-digit
hex, linked_worktree distinguishes a common directory from a worktree Git directory.
Display fields are untrusted local observations; they are not remote identities or
authorization. Existing path/hash ID formulas are unchanged. No remote URL is read
or returned. Config-defined custom layouts are not interpreted.

All discovery/list_sessions calls share the registry pipeline. Per invocation,
metadata GETs run with at most four workers; validated parent links reuse these
results. Status, permission and repository metadata are shared only within the
same canonical directory and configured instance in that invocation. No cache
survives the request. At most two discoveries per Server are admitted; queueing
consumes the same 10s deadline, bounding active discovery jobs to eight. Work is
O(N + D) native calls (N session metadata GETs, 2D state GETs). Native state read
errors yield unknown; missing/forbidden metadata is filtered; other metadata
errors or deadline/cancellation fail the whole request without partial results.
Observed state is not atomic. list_sessions keeps its original input/output
shape but now shares the 1000-entry/10s guard; oversized ACLs fail explicitly.

Bridge guard overlay (accepted 2026-11-04, option b): while this Bridge holds the
session's busy guard, state is never idle. After permission evidence (failed read ->
unknown, pending -> waiting_for_permission), a held submitting/running execution ->
running, waiting_for_permission -> waiting_for_permission, unknown -> unknown;
native status is then ignored for state. The guard is per Bridge process and read
without native I/O (CONTRACTS.md "Session state and the Bridge guard").

Without a guard, session state uses native status and permissions: explicit idle -> idle,
busy/retry -> running, pending matching permission -> waiting_for_permission;
absent/unrecognized/unavailable status -> unknown. Failed permission reads force
unknown. Native raw state is optional. This is a non-atomic observation and never
completion proof; execution correlation remains ADR-011's responsibility.

Amendment (2026-11-04, F-4): OpenCode 1.19.4 lists only non-idle sessions in
`/session/status`. Absence from a successful read of the session's own directory is
therefore idle evidence (`native_state: "idle"`, `native_state_inferred_from_absence:
true`) and yields state idle only with a successful permission read, no pending
permission and no held guard. Unrecognized or unavailable status remains unknown.
CONTRACTS.md "Session state and the Bridge guard" is normative.
Workspace-bound sessions (non-empty `workspaceID`) are excluded (R2-PR16-REVIEW): their
status may live in a workspace-routed instance the directory read does not see, so
absence stays unknown. A 2xx `null` status body is an unavailable read.

History optionally uses native limit (1–200) and opaque before cursor (maximum
2048 URL-safe characters). Preserve the native X-Next-Cursor as next_cursor;
never interpret it as a message ID, fetch an upstream Link URL, or infer EOF
from a full page. A missing cursor means no further cursor is advertised. Omitted
pagination preserves old history behavior (still subject to the 8 MiB transport
cap). Reject an upstream response exceeding the requested message count.

## Discovery, writes and management

Discoverable means static session ACL membership plus current canonical workspace
validation permits metadata/history visibility. Writable additionally requires
mutations enabled on this Bridge and the existing execution/writer/permission
checks; discovery grants nothing. H4-A has no separate per-session read-only vs
write grants: its existing static ACL and global read-only mode are authoritative.
Managed means Bridge owns separately approved creation/process lifecycle. No H4-A
session is adopted as managed and no creation/dynamic write grant exists.

H4-B must introduce distinct explicit metadata-discovery grants before using a
repository-wide native list, then validate every candidate's workspace/instance
and filter output. Proposed read-only GitStorageRoots would authorize only the
confined metadata reader for an approved session; they must never feed Allows,
prompt admission, creation or managed launch. Do not broaden current workspace
Roots to make external Git metadata appear. Implement no such grants in H4-A.

## Amendment A1 (ADR-029 A1, maintainer decision D39, 2026-11-30): root admission when `acl.sessions` is absent

ADR-022 section 12 (D16 Q7, slice S9) required this amendment before any code widens admission. It is **security
critical** and was reviewed independently.

**Rule.** `acl.sessions` is optional.

- **Present and non-empty:** exactly the decision above: static ACL membership **and** current canonical workspace
  validation. The live H6 host keeps this form; nothing changes for it and no migration is forced.
- **Absent:** a session is admitted when its **live directory** resolves to its own canonical path under an allowed root
  whose identity (device, inode) is still the one at startup (`directoryAllowed`, the canonical-path and root-identity
  check; it is **not** `os.OpenRoot`, which confines the reads of `OpenStorage`). The decision is taken **per call** from
  live native data; nothing is stored, restored from history or cached beyond the one bounded in-flight check.
- **Present and empty is refused** (parser and `config check`): an emptied list must never widen access by accident. A
  value that is set but names no session is an error, never root admission.
- **OpenCode sessions only.** A Claude Code session is admitted by the operator list alone (ADR-021 section 6); the
  adapter cannot run without the list.

**Gates changed** (every place that read `Policy.Sessions[id]` for an OpenCode session now asks `Policy.Admits(id)`, which
is the list membership or, in root mode, a valid non-Claude ID; the directory check that follows is unchanged):
`security.Policy.Allows`, `AllowsContext` and `OpenStorage`; `mcp.Server.authorized` (so `get_session`,
`read_session_history`, `send_prompt`, the execution tools, `reply_permission` and `archive_session`) and the dashboard
source's `authorizedOpenCode`. `Policy.Sessions` itself stays the explicit list and is empty in root mode.

**Discovery.** In root mode the candidate set is the **native listing** (`GET /session`), not the ACL IDs: only valid
OpenCode IDs whose listed directory lies lexically under a root are candidates (a prefilter that can only exclude), each is
then authorized exactly like a listed session (a per-session read, the per-call directory check, the final revalidation
before projection), parent links stay "exposed only after independent authorization", and **more than 1000 candidates
fail the call explicitly** instead of listing a partial set. This is the "distinct explicit metadata-discovery grant before
using a repository-wide native list" that the H4-B note above demanded: the grant is the operator's root answer, and the
output is filtered per candidate.

**Single writer.** The per-session writer locks of ADR-010 are taken at start for a list; with no list they are taken at
the first mutation of each session (same directory, file names and flock), so the two modes exclude each other per session.
See CONTRACTS.md "Session admission and writer ownership".

**Audit.** The closed key `admitted_by` (`acl` or `root`) joins the AUDIT-01 line; it never carries a path.

**Residual risk (maintainer-accepted, D39).** Under root admission every OpenCode session whose live directory is under the
root is readable and drivable by Chat, including forgotten sessions and sessions with pre-granted native permissions; on a
shared OpenCode or a shared tree other principals can enlarge the set; a prompt-injected agent that creates a child session
under the root enlarges it. Compensating controls: the root is the operator's own explicit answer, `acl.sessions` stays
available as a tightening, the native harness keeps every permission gate, the audit shows `admitted_by`. The check between
the per-call directory decision and the native mutation is not atomic; that is unchanged from the explicit-list form.
