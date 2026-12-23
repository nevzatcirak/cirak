# Host OpenCode under its own OS user (ADR-038 Q6 (c), slice H1): operator runbook

**Status: reference only. Every live step below is UNVERIFIED.** It was written from ADR-038 (D67, 2026-12-10: Q6 = option (c)), ADR-033 item 2 (the "same OS user" residual) and the earlier
H3 validation (`docs/deploy/SYSTEMD_LOCAL_VALIDATION.md`), and read against the code; **no host, user, unit, file mode or network was touched, and no command here was run.**
The Bridge, its tests and its authors perform none of these steps; the operator does, as the person who owns the host. A line marked `# root` needs root; nothing else does.
**Root never acts inside the new user's own directories** (`/var/lib/cirak-oc/...`): that user's code (an injected OpenCode session, the whole threat model of H1) can plant a symbolic link at any path inside its home, and a command that root runs on such a path (a redirect, `chown`, `chmod`, `install`, `rm`, even a `cat`) follows the link. Every step on those paths is therefore run **as the user** (`runuser -u cirak-oc -- ...`), and root only starts it; the Bridge's own password file is read as the Bridge's user (`runuser -u cirak -- cat ...`) for the same reason. A test fails if a root-level command on such a path comes back into this document.
The five choices ADR-038 left open were **decided by the maintainer on 2026-12-12 (D71)**: see **Decisions** at the end. One point that follows from them is not decided (**DESIGN-QUESTION 6**, at the end).

## 0. What this moves and why

Today the host-mode OpenCode server runs as the Bridge's own user (`cirak`). OpenCode in host mode has no sandbox, so an injected OpenCode session can read everything that user
can: the Bridge's state, every worker's `gh_dir`, `claude/` and, once the workspace plane exists, the workspace daemon's socket (ADR-038 sections 7.1 and 10.5).
Q6 (c) moves **the server process** to a dedicated user that is **not in `cirak-wsx`**, cannot read the Bridge's state, and reaches only the repositories it works on.
The URL (`harness.opencode.url`), the Basic-auth username and the password stay what they are, so the Bridge's client is unchanged. This slice (H1) comes **before W2 and before any
secret enters the workspace plane**.

What it does **not** do: it is not a container, it does not stop the agent reading anything the new user may read (the workspace roots), and the host-mode Claude workers
stay as ADR-035 describes them.

## 1. Names used here (placeholders; the choice is the operator's)

| Placeholder | Meaning | Note |
|---|---|---|
| `cirak` | the Bridge's service user | as installed today |
| `cirak-oc` | the OpenCode user (new) | a system account, no password, login shell `nologin` (decision 2) |
| `cirak-wsx` | ADR-038's workspace-plane group | `cirak-oc` must **never** be a member |
| `cirak-ocws` | the group that shares the workspace roots (decision 1) | `cirak-oc` and `cirak` are its members; it owns nothing under `<state>` |
| `<roots>` | the workspace roots (`CIRAK_ALLOWED_ROOTS`, `worker_roots`) | the only paths the new user may write |
| `<state>` | `state_dir`, `artifact_dir`, the templates file, the registry, token files, every `gh_dir`, `claude/` | the new user gets **no** access to any of them |

Nothing here is a path to copy blindly: replace each placeholder with the real value from `cirak config` on the host.

## 2. First look (read-only; UNVERIFIED on the live host)

1. `cirak doctor` and `cirak status` as the Bridge's user. Since this slice they print an `opencode user:` line. **`warning  opencode user: ... runs as the Bridge's own user (uid N)`** is the
   state to leave (it keeps `cirak doctor` ending **`result: warnings (exit 1)`** until the server runs as another user: decision 5); **`ok  opencode user: ... runs as uid M, not the Bridge's own user`** is the target. `no listening socket ... was seen from this host` means the doctor cannot see the server
   (another host, another network namespace, a container, or it is not running): say so, do not read it as success.
2. `id` for the Bridge's user and the existing groups: `id cirak`. Note which groups it has; `cirak-oc` must have none of them, `cirak-ocws` (section 7) apart.
3. Note the current server's unit and its flags (`systemctl --user cat opencode` or the command line you started it with), the port and the data directory
   (`$XDG_DATA_HOME/opencode`, else `~/.local/share/opencode`). The new server must use the same port.

## 3. Create the user (UNVERIFIED)

```
# root
useradd --system --create-home --home-dir /var/lib/cirak-oc --shell /usr/sbin/nologin cirak-oc
chmod 0700 /var/lib/cirak-oc
id cirak-oc
loginctl enable-linger cirak-oc
```

* `id cirak-oc` must show **only its own group**: not `cirak`, not `cirak-wsx`, not any group that owns `<state>`. If it shows more, stop and remove the extra group.
* `loginctl enable-linger` lets `systemd --user` of `cirak-oc` run without a login (a lingering user unit). The `nologin` shell does not prevent that. UNVERIFIED: that the distribution's
  `systemd --user` starts for an account with that shell. The decided form is the lingering user unit (decision 2); Cirak writes nothing under `/etc`, so a system unit is not an alternative this runbook offers.
* The home is `0700`: the Bridge's user cannot read the new user's data, and the new user's data is not shared with anyone.

## 4. Data directory modes (UNVERIFIED)

OpenCode stores every session and message in `~/.local/share/opencode` (`opencode.db`, `opencode.db-wal`, `opencode.db-shm`, `auth.json`). As the new user:

```
# root
runuser -u cirak-oc -- sh -c 'umask 077; mkdir -p ~/.local/share/opencode ~/.config/opencode'
runuser -u cirak-oc -- chmod 0700 ~/.local ~/.local/share ~/.local/share/opencode ~/.config ~/.config/opencode
runuser -u cirak-oc -- stat -c '%a %U:%G %n' ~ ~/.local/share/opencode
```

Expected: `700 cirak-oc:cirak-oc` for both. Once the server has run, `opencode.db*` and `auth.json` are `0660` (the unit below sets `UMask=0007`, DESIGN-QUESTION 6) and stay private because the directory is `0700` and the group `cirak-oc` has no other member; re-check with `stat -c '%a %n'`
**without printing any file's content** (as the user: `runuser -u cirak-oc -- stat -c '%a %n' ~/.local/share/opencode/opencode.db`). The Bridge's own `cirak doctor` data check looks at the **Bridge user's** `~/.local/share/opencode`, not this one, and **by decision 3 it does not read the new user's data**: this `stat` step is the check.

The provider logins (`auth.json`) belong to the new user. **Do not copy the old user's `auth.json`**: log in as the new user (`runuser -u cirak-oc -- opencode auth login`, UNVERIFIED: the
sub-command name, read it from `opencode auth --help`), so the secret is entered by you, interactively, and never passes through a script or a command line.

## 5. The server's unit (UNVERIFIED)

**Run section 7 first** (review #1156 N3): the group and the shared roots come before the server starts, and the unit's `UMask=0007` and the group the server runs with depend on them. Section 7 is later in this document only because it is about the roots, not the server.

A user unit of `cirak-oc`, `~/.config/systemd/user/opencode.service`. Loopback bind, a private environment file, the same port as before:

```ini
[Unit]
Description=OpenCode server for the Cirak Bridge (own user, ADR-038 Q6 c)

[Service]
UMask=0007
EnvironmentFile=%h/.config/cirak-oc/opencode.env
ExecStart=/absolute/path/to/opencode serve --hostname 127.0.0.1 --port 4096
Restart=on-failure
RestartSec=5
NoNewPrivileges=yes

[Install]
WantedBy=default.target
```

* **Loopback only.** `--hostname 127.0.0.1`; never `0.0.0.0`. After the start, `ss -ltn 'sport = :4096'` must show `127.0.0.1:4096` and nothing wider.
* **The password is not on a command line.** `opencode.env` holds `OPENCODE_SERVER_USERNAME=...` and `OPENCODE_SERVER_PASSWORD=...`, mode `0600`, owner `cirak-oc`, in a `0700` directory. UNVERIFIED: the
  variable names the **server** reads. The client side is documented: `docs/deploy/CREDENTIAL_FILES.md` names `OPENCODE_SERVER_PASSWORD_FILE`, and `docs/QUICKSTART.md` (the client's `OPENCODE_SERVER_USERNAME` and `OPENCODE_SERVER_PASSWORD_FILE`); that the server reads `OPENCODE_SERVER_USERNAME` and `OPENCODE_SERVER_PASSWORD` from its environment is not shown in this repository, so confirm with `opencode serve --help` on the live install.
* **Making `opencode.env`** (the operator, `# root` only to start the commands, from the existing password file, **never printed**): the file is written **by `cirak-oc` itself**, so a link planted
  at that path points only where `cirak-oc` can already write, and root never follows it. There is no `chown`: the file is born owned by its user.
  ```
  # root
  { printf 'OPENCODE_SERVER_USERNAME=%s\n' "$USER_NAME"; printf 'OPENCODE_SERVER_PASSWORD='; runuser -u cirak -- cat "$BRIDGE_PASSWORD_FILE"; } | runuser -u cirak-oc -- sh -c 'umask 077; mkdir -p ~/.config/cirak-oc && chmod 0700 ~/.config/cirak-oc && cat > ~/.config/cirak-oc/opencode.env'
  ```
  where `USER_NAME` is the username the Bridge already uses and `BRIDGE_PASSWORD_FILE` is the Bridge's `OPENCODE_SERVER_PASSWORD_FILE`. Run in bash; keep the shell history off for it. The unit file is written the same way
  (`runuser -u cirak-oc -- sh -c 'umask 022; mkdir -p ~/.config/systemd/user; cat > ~/.config/systemd/user/opencode.service' < opencode.service`, from a file you prepared outside that home).
  Two copies of one secret now exist (the Bridge's file, this one); **a password rotation changes both with the same command, while the server may be running**, or the Bridge gets HTTP 401. Because root never touches
  the path, the rotation has no link to follow either.
* **`UMask=0007`, not `0077` (DESIGN-QUESTION 6).** The workspace roots are shared by group (section 7): a file the server creates in a root must be group-readable and writable, or the Bridge's user (a member of `cirak-ocws`) cannot read what the agent wrote. Files in the new user's home stay private by the `0700` directory, not by the mask; `opencode.env` is made with its own `umask 077` below.
* No `PrivateNetwork=`: the server must reach the model providers. No `ProtectHome=`: it works in its own home. Further hardening is a later slice, not a condition of H1.
* Start it from outside the new user's session: `systemctl --user --machine=cirak-oc@.host enable --now opencode` (`# root`). UNVERIFIED: that `--machine=...@.host` works on the host's systemd version.

## 6. Reaching it from the Bridge (UNVERIFIED)

* `harness.opencode.url` stays `http://127.0.0.1:4096`, the username and `OPENCODE_SERVER_PASSWORD_FILE` stay as they are. Both users share the host's loopback, so nothing in the Bridge changes.
* Any local user can connect to a loopback port; the Basic-auth password is what keeps them out, exactly as today.
* After the cut-over, as the Bridge's user: `cirak doctor`. Expect `ok  opencode reachable at http://127.0.0.1:4096 ...` and `ok  opencode user: ... runs as uid <cirak-oc's uid>, not the Bridge's own user`.
* The old server (the Bridge user's unit) must be **stopped first**: two servers cannot share the port, and a stopped old unit leaves its data directory untouched (the rollback in section 9 needs it).
  `systemctl --user stop opencode && systemctl --user disable opencode` (as the Bridge's user).
* **Existing sessions** live in the old data directory and are not visible to the new server. **By decision 4 there is no migration:** the new user starts clean and the old OpenCode database stays where it is, as the backup (the rollback in section 9 uses it). Do not copy `opencode.db*`.

## 7. The workspace roots, with minimum rights (UNVERIFIED; decision 1)

The new user must write only inside `<roots>`, and the Bridge's user must keep reading what the agent writes. **Decided (D71): a dedicated group `cirak-ocws`, with the setgid bit on the shared roots; no ACLs.**
Per root, as `# root`, **before the server first starts**:

* create the group and add both users: `groupadd cirak-ocws`, `usermod -aG cirak-ocws cirak-oc` and `usermod -aG cirak-ocws cirak`;
* **make both processes take the group (review #1156 N1).** A process gets its groups when it starts, and the Bridge and the OpenCode server are children of a `systemd --user` manager that is **already running** (the Bridge's own, and the one `loginctl enable-linger` started for `cirak-oc` in section 3). A manager keeps the group list it started with and cannot change it, so `cirak restart` or `systemctl --user restart opencode` does **not** bring the new group. Restart the two managers, as `# root`: `systemctl restart user@$(id -u cirak-oc).service` and `systemctl restart user@$(id -u cirak).service` (for `cirak-oc`, `loginctl disable-linger cirak-oc` and then `loginctl enable-linger cirak-oc` does the same). This stops **every** unit of that user: the Bridge, its console unit and any other user unit of `cirak`, and the OpenCode server of `cirak-oc`; an execution in flight is lost, so do it when nothing you care about is running. Units that are enabled start again with their manager; start the others by hand;
* **check it took.** Find each main PID with `systemctl --user --machine=<user>@.host show -p MainPID --value <unit>` (`cirak.service` for `cirak`, `opencode.service` for `cirak-oc`), then `grep Groups /proc/<MainPID>/status`: the line must contain the numeric id of `cirak-ocws` (the third field of `getent group cirak-ocws`). It prints group ids only; no secret is involved. The order is `usermod`, then the manager restarts, then the check, then probe (d);
* give the root to the group: `chgrp -R -P cirak-ocws <root>` and `chmod -R g+rwX <root>` (`chmod -R` skips links by itself);
* set the setgid bit on every **directory** (so a new file or directory keeps the group): `find <root> -type d -exec chmod g+s {} +` (the default `find` never follows a link; `chmod -R g+s` would also put the bit on files, which is wrong);
* the parents of a root: `cirak-oc` needs execute (search) only. Where a parent is not world-searchable: `chgrp cirak-ocws <parent>` and `chmod g+x <parent>` for a parent only you use, or `chmod o+x <parent>` if you accept that. No ACL entry is used anywhere.

What goes wrong: the group also reaches anything else it owns; a member of the group is trusted with every root; the group is read when the user's manager starts; a file made with a stricter mask than `0007` is not readable by the group (see the unit's `UMask`, DESIGN-QUESTION 6); a root created later needs the commands again.
**Never:** a world-writable mode anywhere, a group membership or an extra group on `<state>`, access to `gh_dir`, `claude/`, the token files, the registry, the artifact directory or the templates file.

**Root and the roots themselves.** A root is a tree the new user can write in, so a recursive command run by root over it meets links that user may have planted. Run the commands above **before the server first starts**, with `-P` (never follow a link; `chmod -R` skips links by itself) and on a root you own; to change a root the new user has already written to, change the root directory itself (not recursively) and inspect the tree first. UNVERIFIED on the host's coreutils.

After the setup (probe (d) below): the new user writes a file in a root and the Bridge's user reads it; the new user cannot list `<state>`.

**What the group does not close (review of PR #1600, task #1601; additions, no decision of D71 is changed).**
* **Other entries beside the shared roots.** Section 7 opens the shared roots and lets `cirak-oc` search their parents. It does not close the other entries of a parent: a sibling directory that is `o+rx` stays readable by `cirak-oc` by name (the parent can be searched, not listed, so a guessable name is enough). Before the cut-over, close each sibling to others as its owner (`chmod o-rwx`), and note the old modes first (`stat -c '%a %U:%G %n'`), because the rollback in section 9 cannot restore what it did not record.
* **A directory made later.** A new directory under a parent gets the Bridge's umask (usually `0755`), so it is readable by `cirak-oc` by name from the moment it exists. Make new roots `0700` (or `0750` with the right group) and run the probe below again after any new root.
* **Everything of the Bridge's home that is world-readable.** The probes of section 8 sample the state, the token file, `gh_dir` and `claude/`. If the Bridge's home is `0755`, anything under it that is not `0700` or `0600` is readable too: as `cirak-oc`, list names only (`find <home> -maxdepth 3 -readable ! -type l`, never `cat`) and close what is listed.
* **The shared roots are code the Bridge's user runs.** The new user writes in the shared roots, and the Bridge's user (and, in the two-user Claude mode, the worker users) run git, build tools and Claude Code in them. A hook in `.git/hooks`, `core.fsmonitor`, an alias or `core.sshCommand` in `.git/config`, a project `.claude/settings.json`, a `Makefile` or a package script that `cirak-oc` plants runs with the rights of whoever runs it next. H1 keeps `cirak-oc` from reading the Bridge's state; it does not stop it from handing the Bridge's user code to run. Treat a shared root as untrusted input to those users (for Claude Code: do not load a project's own settings; for git: no repository-local hooks) or accept the residual in writing.
* **The password.** `cirak-oc`'s server reads `OPENCODE_SERVER_PASSWORD` from its environment (section 5). A server started without it listens without Basic auth, and any local user can use it. After the cut-over, `curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:<port>/` with no credentials should print `401` (UNVERIFIED for the pinned OpenCode: the status it answers without a password is not shown in this repository; what matters is that it is not `200`).

## 8. Probes (UNVERIFIED; run after the cut-over, as `# root`, **never print a secret**)

Each probe has a **denial** and a **positive control**; a denial without its control proves nothing (a typo also fails).

| # | Denial (expected: `Permission denied` or `test` false) | Positive control |
|---|---|---|
| a | `id -nG cirak-oc` lists neither `cirak-wsx` nor a group that owns `<state>` | `id -nG cirak` lists the Bridge's groups |
| b | `runuser -u cirak-oc -- ls <state>` and `runuser -u cirak-oc -- test -r <token file>` fail | the same two as `runuser -u cirak --` succeed |
| c | `runuser -u cirak-oc -- ls <a gh_dir>` and `... ls <claude/ directory>` fail; the workspace daemon's socket, when W2 exists, is not reachable by it | the same as `cirak` succeeds |
| d | `runuser -u cirak-oc -- sh -c ': > <state>/.h1-probe'` fails with `Permission denied` (the new user cannot write the Bridge's state) | `runuser -u cirak-oc -- sh -c 'umask 007; : > <root>/.h1-probe'` **succeeds** (`007` is the unit's mask; with `077` this control would fail, DESIGN-QUESTION 6), `runuser -u cirak -- test -r <root>/.h1-probe` succeeds (the Bridge's user reads what the agent wrote), and `runuser -u cirak-oc -- rm <root>/.h1-probe` removes the probe |
| e | `ss -ltn 'sport = :4096'` shows only `127.0.0.1:4096` | `cirak doctor` as the Bridge's user shows `opencode user: ... not the Bridge's own user` |

**A probe that lacks its control fails the slice.** A denial that does not hold (probe b or c succeeds) stops the migration: the user has a group it must not have; remove it before anything else.
(That the new user cannot read `<state>` is the whole point of H1; the doctor line only says whose uid listens, it proves nothing about file access.)

## 9. Rollback (UNVERIFIED)

1. `systemctl --user --machine=cirak-oc@.host disable --now opencode` (`# root`); then `loginctl disable-linger cirak-oc`.
2. As the Bridge's user: `systemctl --user enable --now opencode` (the old unit, whose data directory was left untouched). `cirak doctor` warns again that the server runs as the Bridge's own user: expected.
3. Remove what section 7 added: `gpasswd -d cirak-oc cirak-ocws` and `gpasswd -d cirak cirak-ocws`. The files keep the group `cirak-ocws` and the setgid bit, which is harmless once nobody is a member; remove the group (`groupdel cirak-ocws`) only when nothing is owned by it any more. There is no ACL to remove.
4. Delete the second copy of the password as the user, never as root: `runuser -u cirak-oc -- rm -f ~/.config/cirak-oc/opencode.env`. `shred` is not a guarantee on a journaling or copy-on-write file system; the protection is the `0700` directory.
5. Keep `/var/lib/cirak-oc` until you have exported what you need (its sessions); `userdel -r cirak-oc` destroys them.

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

The maintainer accepted every recommendation. The runbook follows them; none is a question any more.

1. **The workspace root is shared by a group.** A dedicated group `cirak-ocws`, with the setgid bit on the shared workspace root; no ACLs. (Section 7.)
2. **The user is `cirak-oc`, run by a lingering systemd user unit.** Nothing is written under `/etc` by Cirak. (Sections 3 and 5.)
3. **The doctor does not read the new user's OpenCode data.** The runbook's `stat` step (section 4) is the check. (Sections 4 and 10.)
4. **No migration.** The new user starts clean; the old OpenCode database stays where it is, as the backup. (Sections 6 and 9.)
5. **`cirak doctor` keeps the warning, with exit 1, until H1 is set up** (option (a)): `result: warnings (exit 1)` while the OpenCode server runs as the Bridge's own uid; another uid, or a server the doctor cannot see, is exit 0. There is no token to silence it. (Sections 2 and 10.)

## Open point arising from the decisions (DESIGN-QUESTION 6)

6. **The unit's umask.** With a shared group and no ACLs (decision 1), the Bridge's user can read a file the OpenCode server wrote in a root only if that file is group-readable, which needs `UMask=0007` in the unit; the first draft's `UMask=0077` would leave every such file `0600` and unreadable to the Bridge. This runbook writes `0007` (sections 4, 5 and probe (d)); files in the new user's home stay private because its directories are `0700` and its own group has no other member. Whether the Bridge's user must read agent-written files at all, and whether `0007` is acceptable for the database files, is the maintainer's to confirm. Not decided here.

## UNVERIFIED, in one list

The `useradd` and `loginctl` behaviour on the host's distribution; that `systemd --user` runs for a `nologin` lingering account; `systemctl --user --machine=...@.host`; the variable names and flags of `opencode serve`
and `opencode auth login`; that OpenCode honours `UMask=0007` for its files, and that the Bridge's user then reads a file the server wrote in a shared root; that a process picks up a group added with `usermod -aG` only when that user's `systemd --user` manager restarts, and that `systemctl restart user@<uid>.service` is the way to do it; setgid behaviour on the workspace file system; the doctor line against a real `/proc/net/tcp` (it was exercised only with fake tables).
