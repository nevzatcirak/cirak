# Archived agents: the list and the download (task #2723, D213, D214; PR 1 of 2)

When the owner archives an agent (ADR-022 A2 section 6) the Bridge exports the agent's work, verifies the export, archives its sessions and removes its directory. Until now nothing said **which agent**
an export was of. Now it does, and the owner can take the work out through the console.

## The record

`<workspace.artifact_dir>/<workspace id>/archives.json`: mode 0600, the Bridge's uid, closed shape (unknown field, trailing data, a link, a wider mode or a file over 256 KiB: the file is not read and is never
overwritten). One entry per archive: `id` (12 hex digits, the only name a request ever uses), `stamp` and `receipt` (the export's directory and the SHA-256 of its manifest), the workspace id, the workspace's
name and project, the agent, the time, bytes and files, and (optional) the last job, the branch and the published commit. It is written **after** the export verified and **before** anything is removed; a record
that cannot be written refuses the archive (the export stays, the agent is as it was), and an archive that fails after it takes its entry out again.

Exports made before this change have no entry and are not listed (they are still on disk; `cirak workspace` tooling is unchanged).

## The console

| Route | What |
|---|---|
| `GET /archived` | the list, newest first: agent, project, date, size, last job |
| `GET /archived/{id}` | one archive: facts and the sentence that it may hold secrets |
| `GET /archived/{id}/download` | one tar, owner only |

No route takes a path, a stamp or a name. The id is looked up in the record; the export is then **verified again** against the receipt in the record (`wslife.Verify`: every file, every size, every hash,
no extra file, no link). The download is `manifest.json` then the files in the manifest's order, as USTAR (`cirak-<project>-<agent>-<stamp>.tar`, the name is built from the cleaned fields of the record),
with `Content-Disposition: attachment`, `nosniff`, `no-store`, a CSP of `default-src 'none'; sandbox`, the exact `Content-Length`, one download at a time (a second answers 429), bounded by the artifact bound
(413). A file that changes after the check ends the connection short instead of finishing a tar that looks whole. Each download writes one `archive_download` line (archive id, agent, bytes, outcome).
There is no link that works without signing in: the route is behind the gate's sign-in like every page, and `/archived/{id}/download` is the owner-only row (`see: secrets`).

No new socket: the dashboard is the Bridge's own read-only server behind the gate's one socket (`console.socket`); its source reads the record under `workspace.artifact_dir` and has no method that writes.

## Deleting one export (PR 2, D214 G-Archived-One)

The page of one archive has a Delete card: the person types the archive's 12-digit id, the button enables, one POST `/archived/{id}/delete` with exactly `{"confirm":"<id>"}` goes through the gate to
`console.workspaces_socket` (the owner-only write row; no new socket). The Bridge checks the confirmation again and the same-user gate, takes the one download slot (a delete waits for no download: 409
`archive_busy`), verifies the export against the record's receipt (a changed, extra or linked file: 409 `archive_unverified`, nothing removed), takes the record entry out FIRST (so a half-finished removal
never leaves a listed archive that cannot be sent), then removes only the files the manifest names, the manifest and the then-empty directory, one `os.Remove` each, no recursion. One audit line
`workspace_action` with `action=archive_delete` and `archive=<id>`. When `workspace.artifact_dir` is unset the route answers 403 `archive_delete_off`.

## Delete by itself (PR 3, D214)

The list page has the choice "Delete by itself": Never (the default), After 90 days, After a year. It is one small private file, `<workspace.artifact_dir>/archives-policy.json` (0600, the Bridge's uid,
exactly `{"v":1,"keep_days":0|90|365}`; any other shape is an error and deletes nothing). The console saves it with one POST `/archived/policy` `{"keep_days":N}` through the gate to
`console.workspaces_socket` (owner-only write row, audit `archive_policy`). The Bridge sweeps once an hour (the first a minute after the start; none in a read-only process or without
`workspace.artifact_dir`): every archive older than the choice goes through the same `archives.Delete` as the owner's button (verified first; one line `archive delete by itself` each). A week before an archive is
due the Home status says "look" (a `warn` notice, "n archived agents are deleted within a week, as you chose. Download what you want to keep from Archived agents"); the notice text is on `/health`.
All record writes (an archive made, a delete, the sweep) are serialised in the Bridge process.

## Not yet

The last job and the branch show "Not known" until the session layer supplies them (`wslife.AgentFacts`, optional; the branch needs WORK-STATE, PR #2809). The Home notice is the status line and the
health row, not a card of its own on Home.
