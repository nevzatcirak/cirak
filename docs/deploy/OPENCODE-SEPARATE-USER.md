# Host OpenCode under its own OS user (ADR-038 Q6 (c), slice H1): operator runbook

**Status: reference only. Every live step below is UNVERIFIED.** None of it was run on the host. The way to do the move is **one script**, `scripts/ops/opencode-separate-user.sh` (D102): `check`, `apply`, `login`, `verify`, `rollback`. It was run in a sandbox (stub service managers, a fake OpenCode, real users, file systems with access lists; PR #1629), **not on the host, not with real user service managers and not with the real OpenCode**. This runbook was written from ADR-038 (D67, 2026-12-10: Q6 = option (c)), ADR-033 item 2 (the "same OS user" residual), the earlier H3 validation (`docs/deploy/SYSTEMD_LOCAL_VALIDATION.md`) and the script; **writing this document touched no host, user, unit, file mode or network, and no command in it was run on the host.**
The Bridge, its tests and its authors perform none of these steps; the operator does, as the person who owns the host. A line marked `# root` needs root; nothing else does.
**Root never acts inside the new user's own directories** (`/var/lib/cirak-oc/...`): that user's code (an injected OpenCode session, the whole threat model of H1) can plant a symbolic link at any path inside its home, and a command that root runs on such a path (a redirect, `chown`, `chmod`, `install`, `rm`, even a `cat`) follows the link. The script therefore runs every step on those paths **as the user** (`runuser -u cirak-oc -- ...`), and root only starts it; the old user's files are read as the old user for the same reason. A test fails if a root-level command on such a path comes back into this document.
The five choices ADR-038 left open were **decided by the maintainer on 2026-12-12 (D71)**; **D102 changed the first** (access lists, not a group): see **Decisions** at the end. DESIGN-QUESTION 6 is closed by D102 (same place).

## 0. What this moves and why

Today the host-mode OpenCode server runs as the Bridge's own user (`cirak`). OpenCode in host mode has no sandbox, so an injected OpenCode session can read everything that user
can: the Bridge's state, every worker's `gh_dir`, `claude/` and, once the workspace plane exists, the workspace daemon's socket (ADR-038 sections 7.1 and 10.5).
Q6 (c) moves **the server process** to a dedicated user that is **not in `cirak-wsx`**, cannot read the Bridge's state, and reaches only the repositories it works on.
The URL (`harness.opencode.url`) stays what it is, so the Bridge's client is unchanged. This slice (H1) comes **before W2 and before any secret enters the workspace plane**.

**Why access lists and not a group (D102).** A process takes a new group only when its service manager restarts, and the Bridge, the console and every worker run under the Bridge user's manager: the group of D71 item 1 would have restarted all of them. With access lists the script **restarts nothing but the OpenCode server**: the Bridge, the console and the workers keep their process ids.

What it does **not** do: it is not a container, it does not stop the agent reading anything the new user may read (the shared roots), and the host-mode Claude workers
stay as ADR-035 describes them.

## 1. Names used here (the script's defaults; each is an environment variable of the script)

| Name | Meaning | Note |
|---|---|---|
| `cirak` | the Bridge's service user (`OLD_USER`) | as installed today |
| `cirak-oc` | the OpenCode user (`NEW_USER`), made by `apply` | a system account, no password, login shell `nologin` (decision 2) |
| `cirak-wsx` | ADR-038's workspace-plane group | `cirak-oc` must **never** be a member; `check` and `verify` refuse any group but its own |
| `hello shyntr` | the two directories of the workspace that OpenCode may read and write (`SHARED`) | the only entries of the workspace shared with it |
| `/opt/cirak/workspace` | the workspace directory (`WS`) | search only for `cirak-oc`; every other entry is closed to it by name |
| `4196` | the server's port (`PORT`) | the same port as today, on `127.0.0.1` |
| `/usr/local/lib/cirak-opencode` | the root-owned copy of the OpenCode binary (`BIN_DIR`) | `/var/lib/cirak-oc` is the new user's home (`NEW_HOME`) |
| `<state>` | `state_dir`, `artifact_dir`, the templates file, the registry, token files, every `gh_dir`, `claude/` | the new user gets **no** access to any of them |

The defaults are the host's values as the script was written; `cirak config` on the host tells the real ones. Nothing is changed by an environment variable you did not set.

## 2. First look (read-only; UNVERIFIED on the live host)

1. `cirak doctor` and `cirak status` as the Bridge's user. They print an `opencode user:` line. **`warning  opencode user: ... runs as the Bridge's own user (uid N)`** is the
   state to leave (it keeps `cirak doctor` ending **`result: warnings (exit 1)`** until the server runs as another user: decision 5); **`ok  opencode user: ... runs as uid M, not the Bridge's own user`** is the target. `no listening socket ... was seen from this host` means the doctor cannot see the server
   (another host, another network namespace, a container, or it is not running): say so, do not read it as success.
2. `# root`, from a clean root shell (`sudo -i` or `su -`, not `sudo -E`: the script reads its settings from its own environment variables, and variables carried over from your shell could change them): `scripts/ops/opencode-separate-user.sh check`. It changes nothing (`check` is the default) and prints what is there and what `apply` would refuse. It **refuses** when:
   * a tool is missing (`jq`, `curl`, `git`, `setfacl`, `getfacl`), the workspace is not a directory or is a link, the Bridge's config, the OpenCode binary, a Cirak unit of the old user (`opencode.service`, `cirak.service`, `cirak-console.service`: a missing `cirak-console.service` refuses like the others) or the running Bridge is not found (a unit counts as found when the old user's manager reports it **loaded**, `LoadState`, not when its file can be printed), or `harness.opencode.url` is not `http://127.0.0.1:4196`;
   * the server has a Basic-auth password or a username (in the Bridge's config, in the unit's `Environment`, or as an `OPENCODE_SERVER_*` variable of the server or of the Bridge: names only are printed): the script would drop it (see section 6); or the server has a variable whose value has **more than one line** (it cannot be carried to the new server, section 3 step 5; `check` prints the names and stops);
   * a Cirak unit depends on `opencode.service` (it would stop with it);
   * a parent of the workspace is not searchable, the old user's home or the workspace is open to other users, or an entry of the workspace belongs to another user;
   * an access list entry of anybody but the two users is found on the workspace or in a shared directory (the script would drop or hide it), or a shared directory is missing, is a link or does not belong to the old user, or holds a file of another user, or holds a **private** file (not readable by others) that has a second name elsewhere (a list set on it would reach the other name);
   * `dev.tty.legacy_tiocsti` is on (an injected process could type into the operator's terminal);
   * `cirak-oc` already exists and is in a group other than its own, or nobody listens on `127.0.0.1:4196`.
3. It also says how many child processes the OpenCode server has at this moment: **work the server is doing now is lost** when it is replaced. Run `apply` when nothing you care about is running.

## 3. What `apply` does, in order (UNVERIFIED)

`# root`: `scripts/ops/opencode-separate-user.sh apply`. It runs `check` first and stops on any warning, and every step can be repeated.

1. **The user.** `useradd --system --user-group --create-home --home-dir /var/lib/cirak-oc --shell /usr/sbin/nologin cirak-oc` when it does not exist; the home is made `0700` by the user itself. `cirak-oc` has its own group and no other (`id -nG` prints only its name).
2. **Nothing of the new user runs.** It stops the new user's service manager and refuses (with nothing changed in the workspace) when a process of `cirak-oc` is still running.
3. **The binary.** A root-owned copy of the old user's OpenCode in `/usr/local/lib/cirak-opencode`, read as the old user, first run as the new user (a copy that does not run stops here).
4. **The workspace lists** (section 7), set by the owner of the files. A file in a shared directory that has a second name (a `git clone` of a local repository, a package store) is first copied to a file of its own, so that no list reaches the other name; `check` says how many there are.
5. **The new user's home**, written by the new user: `~/.local/share/opencode` and `~/.config/opencode` (`0700`), a copy of the old `opencode.json` or `opencode.jsonc` when there is one (its content is never shown; a `{file:...}` reference in it points at a file the new user cannot read, and `check` warns), `git config --global safe.directory` for each shared directory (git refuses a repository of another user otherwise), **the variables of today's server** (`carry_variables`): every variable of the running old server except the ones a login session or the service manager sets anyway (`HOME`, `PATH`, `LANG`, `LC_*`, `XDG_*`, `DBUS_*`, `SYSTEMD_*`, `SSH_*` and the like) and **except the names that are never carried**: `OPENCODE_SERVER_*` (a password), `CIRAK_*`, `LD_*`, `NODE_OPTIONS`. They go into `~/.config/cirak-oc/opencode.env` (`0600`, written by the new user, `umask 077`), one `NAME="value"` per line with `\`, `"`, `$` and a backtick escaped, and the unit reads it with `EnvironmentFile=-` (the dash: a missing file is not an error). A value is in no output and in no argument list; `check` prints the **names** that will be carried. This file holds whatever the old server held, provider keys included: it is a secret file in `/var/lib/cirak-oc` (`0700`, and the unit below), and it is **kept** by `rollback` (section 9). And the unit below.
6. **Linger and its manager.** `loginctl enable-linger cirak-oc`, the new user's manager is started. The Bridge's manager is not touched.
7. **The cut-over.** The old server is disabled and stopped, the new unit is enabled and started, and the script waits for the listener on `127.0.0.1:4196` to be `cirak-oc`'s. When the new server does not listen, the Bridge is not running, a step fails, or the terminal hangs up, the script **starts the old server again** and says so.
8. **`verify`** (section 8).

The unit, `~/.config/systemd/user/opencode.service` of `cirak-oc`, written by that user (`UMask=0007` is the one DESIGN-QUESTION 6 asked about; see its closing at the end):

```ini
[Unit]
Description=OpenCode server for the Cirak Bridge (own user, ADR-038 Q6 c)

[Service]
UMask=0007
WorkingDirectory=%h
Environment=OPENCODE_DISABLE_AUTOUPDATE=1
EnvironmentFile=-%h/.config/cirak-oc/opencode.env
ExecStart=/usr/local/lib/cirak-opencode/opencode serve --hostname 127.0.0.1 --port 4196
Restart=on-failure
RestartSec=5
NoNewPrivileges=yes

[Install]
WantedBy=default.target
```

* **Loopback only.** `--hostname 127.0.0.1`; never `0.0.0.0`. After the start, `ss -ltn 'sport = :4196'` must show `127.0.0.1:4196` and nothing wider (`verify` checks the listener's user, not the address: look at it).
* No `PrivateNetwork=`: the server must reach the model providers. No `ProtectHome=`: it works in its own home. Further hardening is a later slice, not a condition of H1.
* **Run `apply` inside `tmux` or `screen`.** The script returns to the old server when the terminal hangs up in the cut-over (tested with a real pseudo-terminal in the sandbox); a multiplexer keeps the output and the second chance anyway. `apply` ends the OpenCode server, so work the server is doing now is lost.
* **If the script stops half way** (a network drop, a refusal after the cut-over), it does not resume by itself: read its last line, then either run `apply` again (when the new server already listens it runs only the probes; when nobody listens `check` stops it) or go back with `rollback` (section 9).

## 4. Data directory modes (UNVERIFIED)

OpenCode stores every session and message in `~/.local/share/opencode` (`opencode.db`, `opencode.db-wal`, `opencode.db-shm`, `auth.json`). `apply` makes the directories `0700`; check as the new user, **without printing any file's content**:

```
# root
runuser -u cirak-oc -- stat -c '%a %U:%G %n' ~ ~/.local/share/opencode
runuser -u cirak-oc -- stat -c '%a %n' ~/.local/share/opencode/opencode.db
```

Expected: `700 cirak-oc:cirak-oc` for both directories. The database files and `auth.json` are `0660` or `0600` and stay private because the directory is `0700` and the group `cirak-oc` has no other member. The Bridge's own `cirak doctor` data check looks at the **Bridge user's** `~/.local/share/opencode`, not this one, and **by decision 3 it does not read the new user's data**: this `stat` step is the check.

The provider logins (`auth.json`) belong to the new user. **Do not copy the old user's `auth.json`**: run `scripts/ops/opencode-separate-user.sh login` (UNVERIFIED: the sub-command `opencode auth login` and that it asks interactively), so the secret is entered by you, interactively, as the new user, and never passes through a script or a command line. The script restarts the server afterwards.

## 5. The old server's data (UNVERIFIED)

* **Existing sessions** live in the old data directory and are not visible to the new server. **By decision 4 there is no migration:** the new user starts clean and the old OpenCode database stays where it is, as the backup (the rollback in section 9 uses it). Do not copy `opencode.db*`.
* The old unit is **disabled and stopped**, not removed. `rollback` enables it again.

## 6. Reaching it from the Bridge (UNVERIFIED)

* `harness.opencode.url` stays `http://127.0.0.1:4196`; nothing in the Bridge changes. Both users share the host's loopback.
* **The server has no Basic-auth password today, and this script keeps it so.** Any local user can connect to a loopback port and use the server: that is the position before the move too (`docs/deploy/CREDENTIAL_FILES.md` and `docs/QUICKSTART.md` (the client's `OPENCODE_SERVER_USERNAME` and `OPENCODE_SERVER_PASSWORD_FILE`) describe the client side only). `check` refuses when it finds a password or a username (`OPENCODE_SERVER_*` is never carried to the new unit: it would silently turn the server's authentication into something the Bridge's client does not expect); adding a password is a separate change, not part of H1. `check` also refuses when the server's or the running Bridge's environment has `OPENCODE_SERVER_*` (it prints names only). Other variables of today's server are **carried** (section 3 step 5), so the new server starts with the same environment (provider keys, for example) as today's.
* After the cut-over, as the Bridge's user: `cirak doctor`. Expect `ok  opencode reachable at http://127.0.0.1:4196 ...` and `ok  opencode user: ... runs as uid <cirak-oc's uid>, not the Bridge's own user`.

## 7. The workspace, with access lists (UNVERIFIED; decision 1 as changed by D102)

The new user must write only inside the shared directories (`hello shyntr`), and the Bridge's user must keep reading, changing and deleting what the agent writes. **D102: access lists** (`setfacl`; D71 item 1 chose a group). There is no shared group, no setgid bit, no mode change on any file, so there is nothing to record and nothing to restore by mode. What `apply` sets:

* **In each shared directory**, every directory the old user owns and can write: `cirak-oc` and `cirak` get a named entry `rwx` and a **default** entry `rwx`, so that what is made later in it, by either user, has both. Every file that is writable and has one name: `rwX` for both. What its owner cannot write is given to `cirak-oc` read-only (`rX`). A file with a second name is made a file of its own first (section 3) and then treated like the others. Every `setfacl` is given `-P`: a link is never followed.
* **Every other entry of the workspace** (directories and files directly in it; **a symbolic link directly in it gets no entry and no probe**: `apply` and `verify` skip links, and a link grants nothing by itself, its target's own mode decides): `cirak-oc` is refused by name, `u:cirak-oc:---`, **before** the workspace directory is opened. So opening the parent reveals nothing, whatever mode the entry has.
* **The workspace directory itself**: `u:cirak-oc:--x`, search only: it can open `hello` by name and cannot list. It also has the **default** entry `d:u:cirak-oc:---`, so a directory or file made in the workspace **later** is refused to `cirak-oc` by name from the moment it exists, whatever mode it gets.
* **Root and the roots themselves.** Every `setfacl` runs as the owner of the files (`runuser -u cirak`), not as root: a tree the new user can write in may hold links it planted, and a command root runs over it follows them. Root only runs `chown --from=cirak-oc` in `rollback`, after the new user's processes have ended, with `-P -h`, so that no link is followed and only a file the new user made changes hands.

What goes wrong, and what stays:

* **What is made later in the workspace.** The default entry above covers it, and `verify` makes a directory there (`.h1-later`) and checks that `cirak-oc` can neither read, write nor enter it. The default entry applies to what is made after `apply`; an entry that was there before is closed by name by `apply` itself. A new **shared** directory is not picked up by a second `apply` (it sees the server already moved): `rollback`, then `apply` with `SHARED` set to the new list. (Read from the script; not run on the host.)
* **The shared roots are code the Bridge's user runs.** The new user writes in `hello` and `shyntr`, and the Bridge's user (and, in the two-user Claude mode, the worker users) run git, build tools and Claude Code in them. A hook in `.git/hooks`, `core.fsmonitor`, an alias or `core.sshCommand` in `.git/config`, a project `.claude/settings.json`, a `Makefile` or a package script that `cirak-oc` plants runs with the rights of whoever runs it next. H1 keeps `cirak-oc` from reading the Bridge's state; it does not stop it from handing the Bridge's user code to run. Treat a shared root as untrusted input to those users (for Claude Code: do not load a project's own settings; for git: no repository-local hooks) or accept the residual in writing.
* **A file created with an explicit mode.** The default entry replaces the process umask, but the mask of an access list comes from the mode the program asks for (acl(5), not run here): a program that creates a file with mode `0600` leaves the Bridge's user without access to it until its list is fixed. **So `umask 077` does not make a file private in a shared root** (measured by review #1651 in a temporary directory with a named entry and a default entry, not on the host: a file made under `umask 077` with mode `0666` got `other::r--`, because the default entry's `other` is copied from the directory and the umask does not apply; a file made with an explicit `0600` got `effective:---` for the named user). Only an explicit mode makes a file private there, and then the Bridge's user loses it too. What limits the first case: `$WS` is closed to others, so `other::r--` on a file is reachable only through a path that is itself open. The probes of section 8 create files with an ordinary mode. UNVERIFIED for the files OpenCode and git make.
* **A `chmod 2770` in a shared directory (#1633).** The note of #1633 was not available to this runbook, so only what is known is stated: after `chmod 2770` on a directory that has a default entry, the named entry stays `rwx`, `group::rwx` and `mask::rwx` in the same kind of check by review #1651 (no list was closed by it); the exact case of #1633 is not reproduced here.
* **Other lists.** An entry of anybody but the two users is refused by `check`; should one be added later, `rollback` leaves it on an entry of the workspace as it was (`setfacl -x` of `cirak-oc` only, not `-b`).

**Never:** a world-writable mode anywhere, a group membership or an extra group on `<state>`, access to `gh_dir`, `claude/`, the token files, the registry, the artifact directory or the templates file.

After the setup (`verify`): the new user writes a file in a shared directory and the Bridge's user reads, changes and deletes it, and the other way round; the new user cannot list `<state>` or any other entry of the workspace.

## 8. Probes (`verify`; UNVERIFIED; run by `apply` at the end and by `scripts/ops/opencode-separate-user.sh verify` at any time, **never print a secret**)

Each probe has a **denial** and a **positive control**; a denial without its control proves nothing (a typo also fails). The script prints `control:` for each control and `FAILED` for any probe that does not hold, and ends with `all probes passed` or the count of failures.

| # | Denial (expected: `Permission denied` or `test` false) | Positive control |
|---|---|---|
| a | `cirak-oc` cannot read, write or enter the Bridge's state, config, or the old user's `.claude` | `test -r` as `cirak` succeeds (the script's `control:` line) |
| b | `cirak-oc` cannot read, write or enter the connector token file | `test -r` as `cirak` succeeds |
| c | `cirak-oc` cannot list the workspace directory, nor read, write or enter any entry of it other than the shared directories, nor a directory made there a moment ago (`.h1-later`) | `test -r` as `cirak` succeeds for each entry (the workspace directory itself has no control in the script: it is `--x` for `cirak-oc` and `cirak` lists it) |
| d | nothing below the old user's home is readable for `cirak-oc` (`find -readable`, depth 3, prints no name; a name printed fails the probe) | no control in the script: run the same `find` as `cirak` by hand, it must print names |
| e | `cirak-oc` is in no other group, and the server listens as `cirak-oc` and answers, and **the server has each carried variable** (the names in `opencode.env` are compared with the names in the running server's environment: `the server has the variable X`; names only) | in each shared directory `cirak-oc` writes, `cirak` reads, changes and deletes what it wrote and the reverse, git works, the Bridge and the console run: each step succeeds |

**A probe that lacks its control fails the slice.** A denial that does not hold (probe a, b or c succeeds) stops the migration: the user has access it must not have; run `rollback` before anything else.
(That the new user cannot read `<state>` is the whole point of H1; the doctor line only says whose uid listens, it proves nothing about file access.)

## 9. Rollback (UNVERIFIED)

`# root`: `scripts/ops/opencode-separate-user.sh rollback`.

1. The new server is disabled and stopped, the old unit (the Bridge user's) is enabled and started, and the script waits for it to listen. `cirak doctor` warns again that the server runs as the Bridge's own user: expected.
2. The new user's linger is switched off and its manager stopped. When a process of `cirak-oc` is still running, the script stops there and **keeps the lists** until it ends; run `rollback` again.
3. The lists are removed. In the shared directories the script drops **every** list, also one added by hand since `apply` (it does not keep an entry of anybody else there); from the workspace directory, from each other entry (only the `cirak-oc` entry when an entry of someone else is there, else all of it, with the mask that is left), and from the shared directories after a file the new user made has been given back to `cirak` (`chown --from=cirak-oc`, no link followed).
4. **Nothing is deleted**: the user `cirak-oc`, `/var/lib/cirak-oc` (its sessions), the root-owned binary copy and the old data directory stay. The kept home also holds the **copied settings and keys**: `~/.config/opencode/opencode.json*` and `~/.config/cirak-oc/opencode.env` (the carried variables, `0600`; provider keys among them); `rollback` does not remove them, `userdel -r cirak-oc` does, and until then they sit in `/var/lib/cirak-oc`. `userdel -r cirak-oc` destroys the sessions; do it only when you have exported what you need. File modes were never changed, so none are restored.

## 10. What the doctor and status line do, and do not

`cirak doctor` and `cirak status` read **`/proc/net/tcp` and `/proc/net/tcp6`** (the kernel's tables, bounded to 2 MiB, nothing executed, no file of the server opened), find the **listening** sockets on the
port of `harness.opencode.url` that match its loopback address (or a wildcard), and compare the owning uid with the Bridge's own (`--from-unit`: the unit's account).
It is a **warning**, not a refusal, **and by decision 5 `cirak doctor` keeps it, ending `result: warnings (exit 1)`, until the server runs as another user** (a test pins that). It says nothing about a server on another host, in another network namespace or in a container, about a URL that is not loopback, or about a table it cannot read; each of those
is an `ok` line that says the check was not made. It is **not** a proof of confinement: the probes of section 8 are.

**What the reader matches, and what it does not (every case fails open: the line says the check was not made, never a wrong "another user").** For an IPv4 URL it matches only `127.0.0.1` (and the wildcard `0.0.0.0`) in `/proc/net/tcp`
and the IPv6 wildcard in `/proc/net/tcp6`; any other `127.0.0.0/8` address (for example `127.0.0.2`) is not matched, and there is no IPv4-mapped listener (`::ffff:127.0.0.1`) match in `tcp6`. The address columns are hexadecimal in the
kernel's byte order, read as little-endian (right for amd64 and arm64; a big-endian host is not exercised). For `localhost` both families are read. A table over 2 MiB, a row that does not parse and a missing `tcp6` are skipped or read as
"no listener seen".

## Decisions (maintainer answer D71, 2026-12-12)

The maintainer accepted every recommendation. Item 1 was **changed by D102**; the rest stand. The runbook follows them; none is a question any more.

1. **The workspace roots are shared by access lists** (**changed by D102**; D71 item 1 said a dedicated group `cirak-ocws` with the setgid bit and no ACLs). The reason is in section 0: a group needs a restart of the Bridge's service manager. (Sections 0, 3 and 7.)
2. **The user is `cirak-oc`, run by a lingering systemd user unit.** Nothing is written under `/etc` by Cirak. (Section 3.)
3. **The doctor does not read the new user's OpenCode data.** The runbook's `stat` step (section 4) is the check. (Sections 4 and 10.)
4. **No migration.** The new user starts clean; the old OpenCode database stays where it is, as the backup. (Sections 5 and 9.)
5. **`cirak doctor` keeps the warning, with exit 1, until H1 is set up** (option (a)): `result: warnings (exit 1)` while the OpenCode server runs as the Bridge's own uid; another uid, or a server the doctor cannot see, is exit 0. There is no token to silence it. (Sections 2 and 10.)

## DESIGN-QUESTION 6, closed by D102

6. **The unit's umask.** It asked how the Bridge's user could read a file the server wrote in a shared root when the shared root was a group and the umask `0077` would leave it `0600`. With access lists (D102) a default entry replaces the mask in a shared root: the lists `apply` sets give `cirak` and `cirak-oc` the default entry `rwx` on every shared directory, and the process umask does not apply to what is made there. The unit keeps `UMask=0007` (its files in its home stay private because the directories are `0700`; in a shared root the umask does not apply at all, so `0007` is **not** as private as `0077` there, see the explicit-mode paragraph of section 7). The probes of section 8 create their files under `umask 077` on purpose: they would fail if the umask were not replaced. What the default entry does not cover is a file made with an explicit mode (section 7). Nothing is left open here.

## UNVERIFIED, in one list

The `useradd` and `loginctl` behaviour on the host's distribution; that `systemd --user` runs for a `nologin` lingering account; `systemctl --user -M <user>@.host` (the form the script uses); the flags of `opencode serve` and `opencode auth login`; that the pinned OpenCode starts without a password and answers `/session`; access list behaviour on the workspace file system (the sandbox used ext4-like lists), including the mask of a file made with an explicit mode; that `legacy_tiocsti` exists on the host's kernel (it does not before Linux 6.2, and `check` then reads it as off); that `rollback` leaves a workspace as it was; the doctor line against a real `/proc/net/tcp` (it was exercised only with fake tables).
