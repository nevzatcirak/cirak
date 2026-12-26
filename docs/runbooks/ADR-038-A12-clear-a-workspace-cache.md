# Runbook: clear a workspace's download cache (ADR-038 A12, until slice 2)

The console says "The workspace's download cache is full" when a start finds the cache at its limit (half of the template's `disk_gib`, ADR-038 A10). Until the console button and
`cirak workspace cache clear <id>` exist (slice 2), this is the operator's step.

## 1. Empty the cache of one workspace

1. Stop the workspace in the console and wait until it shows stopped.
2. On the Bridge's host, as root (the files are the container's mapped uid's, which the Bridge's own user may not be able to remove: ADR-038 A12 section 1):
   `find <state_dir>/<id>/cache -mindepth 1 -delete`
3. Start the workspace. The next run downloads again.

Nothing else of the workspace is touched: not `cache/` itself, not `work/`, `claude/`, the profile or the records.

## 2. The live check of the cleaner

With a parts volume of this release (`cirak-ws-run version` and `cirak-ws-run clean x`, the second refused with exit 125), in a stopped workspace whose cache holds Go's module cache
(`go mod download` in a run), call the provider's clear (slice 2's surfaces, or a test build). **Expected:** success, an empty `cache/` with the directory itself kept, and no
`cirak-clean-` container in `docker ps -a` afterwards. **Not run by any worker** (no worker may touch a daemon).
