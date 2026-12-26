# Runbook: clear a workspace's download cache (ADR-038 A12)

The console says "The workspace's download cache is full" when a start finds the cache at its limit (half of the template's `disk_gib`, ADR-038 A10). Since slice 2 (WS-CLEAN-2, A12
section 8) there are two ways to empty it; the step on the host as root (section 1 below) is the last resort.

## 0. The button or the command

1. Stop the workspace in the console and wait until it shows stopped.
2. **Either** open its page: the Downloads part shows the size and, when `console.workspaces_socket` is configured, the **Clear downloads** button; confirm the question.
   **Or**, on the Bridge's host as the service user: `sudo -u <service user> cirak workspace cache clear <workspace id> --ticket <ticket>` (the ID is on the workspace's page; the ticket is
   written in the audit line). Exit 0: cleared; 1: refused, with the closed word and a sentence (`workspace_busy`: it is still running; `workspace_storage`: something could not be removed,
   try once more); 2: a usage error.
3. Start the workspace. The next run downloads again.

## 1. Empty the cache of one workspace (the last resort)

1. Stop the workspace in the console and wait until it shows stopped.
2. On the Bridge's host, as root (the files are the container's mapped uid's, which the Bridge's own user may not be able to remove: ADR-038 A12 section 1):
   `find <state_dir>/<id>/cache -mindepth 1 -delete`
3. Start the workspace. The next run downloads again.

Nothing else of the workspace is touched: not `cache/` itself, not `work/`, `claude/`, the profile or the records.

## 2. The live check of the cleaner

With a parts volume of this release (`cirak-ws-run version` and `cirak-ws-run clean x`, the second refused with exit 125), in a stopped workspace whose cache holds Go's module cache
(`go mod download` in a run), call the clear (the button or `cirak workspace cache clear`, section 0). **Expected:** success, an empty `cache/` with the directory itself kept, and no
`cirak-clean-` container in `docker ps -a` afterwards. **Not run by any worker** (no worker may touch a daemon).
