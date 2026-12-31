# File for an agent: slice 1, the folder and the store (task #2755, #2883, D237 (6))

An owner will be able to give one agent a file (a PDF "for the site", a few images) from the agent's page. This slice is the folder and the store with their bounds and refusals. **Nothing calls
it yet**: no route, no socket, no button (slice 2), no list or removal on the page (later slices). `internal/workspace/inbox`.

## Where
`/work/.inbox/<agent>/` in the container, `<state_dir>/<id>/work/.inbox/<agent>/` on the host. It lies outside every agent's repository (layout 2: `/work/<agent>` is the repository), so git is told
nothing and nothing is committed by itself; the agent copies what it wants into its repository. **Layout 1** (`/work` is itself a repository) is refused (`refused`/`old_shape`): the Bridge never writes
into an agent's `.git`. The folders are made by the Bridge (0750, the container user's search entry through the provider's ACL), must be directories of the Bridge's uid and never links.

## The file
- The name is cleaned by the Bridge, never the browser's: ASCII letters, digits, `.`, `_`, `-`; anything else becomes one `_`; no leading or trailing `.` `_` `-`, no run of dots; 1 to 64 characters, the
  extension kept; a name with a separator, a control or a direction character, or that cleans to nothing is `bad_name`. A name taken gets `-2`, `-3` before its extension; nothing is ever replaced.
- At most **16 MiB** a file, **8** entries and **64 MiB** in an agent's folder (`too_big`, `too_many`); an empty file is refused (`refused`/`empty`).
- Written to a temporary name (0600, through an `os.Root`, so no link leads out of the work directory), synced, given the container user's read entry (0640, never an execute bit; the `Shaper`,
  slice 2 supplies the provider's `FileACL`), then linked under its name (a link never replaces a file) and the temporary name removed. A cut write leaves a temporary file that the next put sweeps after an hour.
- The Bridge never reads, scans, runs, unpacks or sniffs the content. It keeps the size and the first 12 hex digits of the SHA-256 for the audit line (slice 2), never the content or the browser's raw name.
- The path for Chat's sentence is `inbox.ContainerPath(agent, name)`, built from cleaned names only.

## Not here
The gate template, the socket, the audit line and the owner-only access row (slice 2); the button, the sentence and the list (slice 3); removal (slice 4); the Kubernetes provider (no host folder). The
bounds count bytes in the folder, not yet against the workspace's `disk_gib`.

## Decisions taken from the proposal's recommendations (the questions on #2755 have no answer yet)
`.inbox` outside the repository; 16 MiB / 8 / 64 MiB; the agent may overwrite or delete its own copies (it has write on `work`); layout 1 refused; the owner sees the list; the owner alone may give a file.
