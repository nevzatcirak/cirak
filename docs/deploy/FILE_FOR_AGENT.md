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
- Written to a temporary name (0600, through an `os.Root`, so no link leads out of the work directory), synced, given the container user's read entry (0640, never an execute bit) and linked under
  its name (a link never replaces a file); the temporary name is removed. **The shaping is given the OPEN HANDLE, never a path** (`Shaper.Dir(*os.File)`, `Shaper.File(*os.File)`: slice 2 supplies the provider's
  `FileACL` as `Fsetxattr` on the descriptor): an agent has write on `/work` and could swap a path between the write and the shaping. After the link the folder is looked up again and must be the one
  the file went into, else the file is removed and nothing is told as stored. A cut write leaves a temporary file that the next put sweeps after an hour (only `.tmp-` files, never a final file).
- **The body is spooled without the lock.** One mutex for each agent's folder is taken only for the folder and the count, and again for the count of finals, the name and the link; the bytes are read
  in between, within `Folder.ReadTimeout` (2 minutes by default; a body that is also a `Closer` is closed at the timeout). A stalled upload never blocks another workspace or another file. Temporary
  files do not count toward the 8 entries; 8 of them in flight (or cut and under an hour old) make the next put `too_many`.
- The Bridge never reads, scans, runs, unpacks or sniffs the content. It keeps the size and the first 12 hex digits of the SHA-256 for the audit line (slice 2), never the content or the browser's raw name.
- The path for Chat's sentence is `inbox.ContainerPath(agent, name)`, built from cleaned names only.

## Not here
The gate template, the socket, the audit line and the owner-only access row (slice 2); the button, the sentence and the list (slice 3); removal (slice 4); the Kubernetes provider (no host folder). The
bounds count bytes in the folder, not yet against the workspace's `disk_gib`.

## What is true about the agent and `.inbox`
The agent has write on `/work` (the workspace's default ACL) and read on the folder and its files: the folders are 0750 of the Bridge's uid and the files 0640, so it can **read** a file but **cannot
overwrite or delete** one inside the folder (it can `cp` it out). It CAN rename or replace `.inbox` itself (a parent it can write): the Bridge then makes a fresh folder (the bounds start from zero; harmless,
the owner is the one giving files), and a folder the agent made itself (not the Bridge's uid) makes the feature refuse (`refused`/`folder`) until it is removed: the agent's power over its own workspace.

## Disk
The bounds count bytes in the folder, not against the workspace's `disk_gib`: at most 64 MiB for an agent and up to 16 agents a workspace is **1 GiB of owner-given files outside `disk_gib`**. Slice 2
either counts it or the page says so (DESIGN-QUESTION).

## Decisions taken from the proposal's recommendations (the questions on #2755 have no answer yet)
`.inbox` outside the repository; 16 MiB / 8 / 64 MiB; layout 1 refused; the owner sees the list; the owner alone may give a file. (The proposal said the agent may overwrite or delete its copies: it can
not, see above; question 3 of #2755 is now whether the owner wants it to.)
