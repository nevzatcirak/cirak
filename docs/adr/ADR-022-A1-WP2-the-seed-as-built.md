# ADR-022 A1, slice WP2 as built: the repository is in the workspace before its first start

Date: 2026-12-25. Status: **PROPOSED** (task #1811, amended by FIX-1821 #1833 after the reviews #1823, #1824 and #1828; slice WP2 of ADR-022 A1, D117 WP-DQ-2 (a) and WP-DQ-3; it changes no D-item). Reviews A and C follow. This record says what the code does; the design is
section 5 of ADR-022 A1 (PR #1797), which this record does not repeat.

## 1. What was built

- **`internal/workspace/seed`**: `Seeder.Seed(ctx, Request)` is the seam, "seed this workspace's directory from this project directory". The caller names the source (`<clone_root>/<name>`), the registry
  remote, the container user's mapped uid and whether the container has never run. Nothing here knows what a project binding is (WP1); WP1 only has to supply the source.
- **Order: `Create`, seed, `Start`.** `workspaceEnsurer.WorkDir` (`cmd/cirak/workspaceensure.go`) calls the seed after the create and before the start. A root that is not a project's is not touched (the
  `source` function says no); **nothing supplies a source yet, so nothing is seeded in production until WP1**. A project's workspace that already runs and is not seeded is refused; a seed that fails
  is refused with the existing storage word (the closed reason goes to the journal), and the container is not started.
- **No start while the seed is unfinished (FIX-1821).** `wslife.Deps.StartGuard` is asked in the one place every lifecycle start passes (`ensureRunning`: a prompt's autostart and the console's Start of TF1c), **before** the start cap, the
  daemon and the health check; a refusal is `FORBIDDEN workspace_not_seeded`, one audit line (`refused start refused not_seeded`) and nothing of what the guard said. The Bridge's guard (`seedStartGuard`, `cmd/cirak/workspaceensure.go`)
  refuses a workspace whose marker says `copying` or cannot be read; no marker and `done` are not held. **What WP2 alone cannot know** is a created workspace of a project root with **no marker yet**: which root is a project's is WP1's
  data (#1825), so until WP1 supplies it that window is closed only by the seed's own ensure (it seeds before it starts) and by the second line of defence below. **DESIGN-QUESTION WP2-DQ-2 for WP1:** pass `StartGuard` the
  project set too (a project workspace with no marker is refused as `workspace_not_seeded`), or have the Bridge write the marker `copying` at `Create` for a project root.
- **The proof is asked again (FIX-1821).** `Request.Recheck` (the ensurer gives `Provider.NeverStarted`) is asked after the copy and before the grant, and again before the marker `done`: a start in between ends the seed as
  `seed_started`, the marker stays `copying`, the copy is left as it is (the container may have written into it) and neither the grant nor `done` is written. An error from it is "started"; a request without it is `seed_invalid_request`.
  **A workspace that was started during its seed is left unseeded for good** (the marker says `copying`, the container has run): the way out is to delete the workspace (the start guard makes this case rare, the re-check makes it safe).
- **The seed step has a bound of its own (FIX-1821).** The ensure's two minutes bound the provider calls; the seed runs under `seedEnsureTimeout` (12 minutes, above `Seeder.Timeout`'s ten), and what follows the seed (the start) gets a fresh
  two minutes. A copy that needs three minutes is no longer cut by the ensure.
- **`docker.Provider.NeverStarted`**: true only while the daemon says `created` (a container that ran and stopped says `exited`). The seed writes, and removes a half-made copy, only while this is true.
- **`docker.GrantTree` refuses a regular file with more than one link** (`ErrGrantLinked`, read on the open descriptor, not on the name) and does not change it: the grant no longer depends on git's behaviour
  for the Bridge's own clone to stay unwritable. Directories are not counted.

## 2. The steps (one step: the container has never run)

1. The request is clean (absolute clean paths, a valid name under a safe clone root, a remote that `projects.ParseRemote` accepts, a container uid that is neither root nor the Bridge); one lock per workspace directory.
2. The marker `<state_dir>/<id>/seed` (outside `work/`): `done` answers nil and does nothing (also after the first start); `copying` is a crash; none needs an empty `work/` (anything else is `seed_workdir_not_empty`
   and nothing is removed); any other word, a link, a directory or a long file is `seed_marker`. **If the container may have run, nothing is written and nothing is removed (`seed_started`).**
3. **Git**: `git --version` in the closed environment; a line that does not parse, or a version below the **feature floor 2.30**, is `git_too_old` (section 4: not a security floor); a git that cannot start is `git_unavailable`.
4. **The source preflight** (through an `os.Root`, nothing followed): a real directory of the Bridge's own; `.git` a real directory (not a file, not a link); no `objects/info/alternates`, `http-alternates`,
   `shallow`, `info/grafts`, `commondir`; **nothing under `.git` but plain files and directories** (a link, a FIFO, a socket or a device is refused); the whole tree within `projects.clone_max_bytes`, else `seed_too_large`
   with **nothing written**. All of this comes before the first write.
5. The marker `copying` (a temporary file, a sync, a rename, a sync of the directory), then the leftovers of a crashed copy are removed with an `os.Root` (never anything else).
6. `git -c protocol.allow=never -c protocol.file.allow=always -c core.hooksPath=/dev/null -c core.fsmonitor=false -c credential.helper= -c core.logAllRefUpdates=false clone --no-local --no-hardlinks --template= --no-tags --single-branch -- <source> <work>`,
   with the environment of `projects.CloneEnv` (seven variables, a private empty `HOME` and gitconfig made for this call and removed after it) and the working directory that private home, **never `work/`**. The copy is
   measured every 250 ms while it is made and stopped over the bound (`seed_too_large`), **and once more after git ends** (a copy that passed the bound between two polls is still refused); the whole seed has a timeout (default ten minutes; `seed_timeout`; the marker stays `copying`).
7. `git --git-dir=<work>/.git ... remote set-url origin <the registry remote's https URL>` (built from `projects.Remote`, never from a request).
8. `projects.VerifyClone(work, remote)`: a real directory, a real `.git`, the single origin exactly that URL, no executable hook; `.git/logs` is removed if it exists (with `core.logAllRefUpdates=false` it should not: the reflog would name the Bridge's clone and the host's user and name).
9. **`Recheck`**, then `docker.GrantTree(work, bridge, container uid)`, **`Recheck` again**, then the marker `done`. Only after `done` is the workspace a seeded one.

A refusal is one of ten closed words (`seed_invalid_request`, `seed_source_unsafe`, `seed_too_large`, `git_too_old`, `git_unavailable`, `seed_failed`, `seed_timeout`, `seed_started`, `seed_workdir_not_empty`, `seed_marker`);
no path, no output of git and no text of the repository reaches a caller or a log.

## 3. Crashes

| Crash or failure at | Left | The next call |
|---|---|---|
| before the marker | nothing | seeds |
| git fails or is lost after a partial clone | marker `copying`, a partial `work/` | removes it (never started) and seeds again |
| `set-url` fails | marker `copying`, a full clone with the host path as origin | the same |
| the origin is not the registry's | marker `copying` | the same |
| `GrantTree` meets a second link | marker `copying` | the same (the cause is seen again if it is still there) |
| a timeout, a cancelled context | marker `copying` | the same |
| the container is started after the copy, before the grant (or after the grant, before `done`) | marker `copying`, the copy left, no grant (or no `done`) | `seed_started` for good (the container has run): delete the workspace |
| after `done` | seeded | nil, nothing is done |

Each row is a test that runs the failing step and then a healthy call and checks that only the new copy is left.

## 4. The git version: a feature floor, not a security floor

This follows ADR-022 A1 as amended by PR #1797 at `b23ea8a` (FIX-1797-2, #1817, "Version"): **the seed does not depend on a version string**, and this PR does not merge that branch, it cites its text. A distribution backports the
fixes and keeps the upstream number (Ubuntu 24.04, this host class, prints `2.43.0` for a patched build), so a table of version numbers refuses a patched git and passes an unpatched self-built one. The first version of this record
(task #1811) carried such a table (2.45.1 and the maintenance releases); **it is removed** (WP2-DQ-1 is closed by #1797's text: no operator key, no distribution table).

- **`git_too_old` means only "git cannot run the seed's argv"**: `git --version` does not parse, or is below the feature floor **2.30** (`seed.FloorOK`; a round number older than every flag of the argv). `2.43.0` and `2.45.1` are
  accepted; `2.29.x` and an unparseable line are refused.
- **The mitigation is the argument, not the number:** `--no-local` sends the objects through git's transport (they are verified again and the raw copy of `objects/`, the shortcut the 2024 issues were about, does not happen), and the source
  preflight (no alternates, shallow, grafts, commondir or link under `.git`) does not read the version. Real git (this machine's, 2.43.0) runs the seed against a source whose own configuration names an fsmonitor, a hooks path, a
  filter, a textconv, `uploadpack.packObjectsHook`, `core.alternateRefsCommand`, `core.gitProxy` and `core.sshCommand`: no sentinel is ever created.
- **UNVERIFIED (from memory, no network, as #1797 says):** that every flag of the argv exists from 2.30; what each git version does with `--no-local` on a hostile source (only this machine's 2.43.0 was run); and what the **later**
  security releases of git (2025 and after, for example the 2.43.5 to 2.43.7 line) concern: a clone of a hostile repository without submodules is probably unaffected, but this record did not assess them (R1821-A P3-5).

## 5. What a person sees who then asks for a commit and a push

The seed makes the checkout and its `origin`, and nothing else (no name, no e-mail, no credential, no helper: its configuration is what git wrote, `--template=` is empty, the private home is gone).

- **A commit:** the clone has no `user.name` or `user.email`, and the container's user has whatever the image or the profile gives. **Nothing in WP2 sets an identity**, so `git commit` answers "Author identity
  unknown" unless the image's global configuration or the agent supplies one with `-c`. What is missing: an identity source (a profile setting, or the agent passing `-c user.name -c user.email`).
- **A push:** `origin` is the registry's https address. A push needs a login: the profile's GitHub login is a secret delivered as the `gh` host file (ADR-038 A4, A2 2.1 (c)), and git must be told to use it
  (`gh auth setup-git`, or a credential helper), **which the seed does not do and which is UNVERIFIED in the image**. The egress allow list must also let `github.com` through. A workspace with the
  `untrusted` template holds no secret, so it **cannot push and the answer must say so** (the `can_push` field of WP3).
- **What works without any of it:** reading, editing and building in `/work`, `git log`, `git diff`, `git status`, branches and local commits once an identity is given.

## 6. Residuals and limits

- **The copy is the Bridge's clone as of its last refresh** (WP-DQ-3, accepted for WP2; WP5 refreshes the Bridge's clone before the seed).
- **Submodules are not populated and LFS files are pointers** (the Bridge's own clone has them so); the seed promises neither.
- **A hostile repository** cannot run anything through the seed: a clone copies no hook and no configuration, `.gitattributes` can only name a driver that no configuration defines, and the checkout of a
  tracked link, a gitlink or an LFS pointer writes text and links only (the grant skips links and never follows one). The tests use a real git and a repository that names every one of these.
- **Disk:** one more copy of the project, bounded by `projects.clone_max_bytes`; the workspace's own disk accounting is not built (UNVERIFIED how long a 2 GiB local copy takes; a live probe in the A1 live check).
- **`--no-local` is the argument** (A1 chose it and left WP2's review free to overrule it; the first version of this record kept the local copy): the objects go through the transport, **at the cost of a second pack of the project's size**
  (UNVERIFIED how long that takes for a 2 GiB repository: the A1 live check). `--no-hardlinks` stays in the argv (it is then moot, and keeps the property true if a git ever copies files).
- **Not wired in production** until WP1 supplies `source`; the tests drive the ensurer with a fake `source`.
- **`NeverStarted` is the current container's state, not a history** (R1821-A P3-3): if a container is ever removed and made again after it ran, the new one says `created` while `work/` may hold the earlier run's files. The **marker** is the
  proof (the seed writes only with no marker and an empty `work/`, or removes only under `copying`), and WP2 asks the daemon in addition.
- **A workspace that exists before WP1 binds its root** (R1821-C P3-4): marker missing, container `exited`: `NeverStarted` is false, the answer is `seed_started` in the journal and the generic storage word to the caller, for good. **WP1
  must record this** and give the operator the way out (delete the workspace), or a distinct word.
- **After the seed**, `work/.git/config` is writable by the container by design: any later host-side git on `work/` (WP4's archive, WP5's refresh) must run in the same closed environment with the same `-c` flags.
- **Not done:** the source preflight's walk ignores the context (a cancel waits for it; bounded by the 2 000 000 entry cap); `Seeder.locks` grows by one entry per workspace directory; the Bridge's own clone is not trusted in `single_user`
  (a Claude worker with the Bridge's uid can edit it): the preflight and the argument above are what stand between that and the copy (R1821-C P3-3, P3-5).
