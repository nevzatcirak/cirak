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

## Not in this PR (PR 2)

Deleting one export, the "Delete by itself" choice and the notice on Home. The last job and the branch are shown when the session layer gives them (`wslife.AgentFacts`, optional); production does not
yet (the branch needs WORK-STATE, PR #2809), so the page says "Not known".
