# Host OpenCode under its own OS user (ADR-038 Q6 (c), slice H1): operator runbook

**Status: reference only. Every live step below is UNVERIFIED.** It was written from ADR-038 (D67, 2026-12-10: Q6 = option (c)), ADR-033 item 2 (the "same OS user" residual) and the earlier
H3 validation (`docs/deploy/SYSTEMD_LOCAL_VALIDATION.md`), and read against the code; **no host, user, unit, file mode or network was touched, and no command here was run.**
The Bridge, its tests and its authors perform none of these steps; the operator does, as the person who owns the host. A line marked `# root` needs root; nothing else does.
**Root never acts inside the new user's own directories** (`/var/lib/cirak-oc/...`): that user's code (an injected OpenCode session, the whole threat model of H1) can plant a symbolic link at any path inside its home, and a command that root runs on such a path (a redirect, `chown`, `chmod`, `install`, `rm`, even a `cat`) follows the link. Every step on those paths is therefore run **as the user** (`runuser -u cirak-oc -- ...`), and root only starts it; the Bridge's own password file is read as the Bridge's user (`runuser -u cirak -- cat ...`) for the same reason. A test fails if a root-level command on such a path comes back into this document.
Where ADR-038 leaves a choice open, this runbook shows the options and does not decide: see **DESIGN-QUESTION 1 to 5** at the end.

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
| `cirak-oc` | the OpenCode user (new) | a system account, no password, login shell `nologin`; DESIGN-QUESTION 2 for the name |
| `cirak-wsx` | ADR-038's workspace-plane group | `cirak-oc` must **never** be a member |
| `cirak-ocws` | the group of DESIGN-QUESTION 1, option G only | only if that option is chosen |
| `<roots>` | the workspace roots (`CIRAK_ALLOWED_ROOTS`, `worker_roots`) | the only paths the new user may write |
| `<state>` | `state_dir`, `artifact_dir`, the templates file, the registry, token files, every `gh_dir`, `claude/` | the new user gets **no** access to any of them |

Nothing here is a path to copy blindly: replace each placeholder with the real value from `cirak config` on the host.

## 2. First look (read-only; UNVERIFIED on the live host)

1. `cirak doctor` and `cirak status` as the Bridge's user. Since this slice they print an `opencode user:` line. **`warning  opencode user: ... runs as the Bridge's own user (uid N)`** is the
   state to leave; **`ok  opencode user: ... runs as uid M, not the Bridge's own user`** is the target. `no listening socket ... was seen from this host` means the doctor cannot see the server
   (another host, another network namespace, a container, or it is not running): say so, do not read it as success.
2. `id` for the Bridge's user and the existing groups: `id cirak`. Note which groups it has; `cirak-oc` must have none of them except by DESIGN-QUESTION 1.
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
  `systemd --user` starts for an account with that shell; if it does not, see the DESIGN-QUESTION 2 alternative (a system unit with `User=cirak-oc`).
* The home is `0700`: the Bridge's user cannot read the new user's data, and the new user's data is not shared with anyone.

## 4. Data directory modes (UNVERIFIED)

OpenCode stores every session and message in `~/.local/share/opencode` (`opencode.db`, `opencode.db-wal`, `opencode.db-shm`, `auth.json`). As the new user:

```
# root
runuser -u cirak-oc -- sh -c 'umask 077; mkdir -p ~/.local/share/opencode ~/.config/opencode'
runuser -u cirak-oc -- chmod 0700 ~/.local ~/.local/share ~/.local/share/opencode ~/.config ~/.config/opencode
runuser -u cirak-oc -- stat -c '%a %U:%G %n' ~ ~/.local/share/opencode
```

Expected: `700 cirak-oc:cirak-oc` for both. Once the server has run, `opencode.db*` and `auth.json` must be `0600` (the unit below sets `UMask=0077`); re-check with `stat -c '%a %n'`
**without printing any file's content** (as the user: `runuser -u cirak-oc -- stat -c '%a %n' ~/.local/share/opencode/opencode.db`). The Bridge's own `cirak doctor` data check looks at the **Bridge user's** `~/.local/share/opencode`, not this one (DESIGN-QUESTION 3).

The provider logins (`auth.json`) belong to the new user. **Do not copy the old user's `auth.json`**: log in as the new user (`runuser -u cirak-oc -- opencode auth login`, UNVERIFIED: the
sub-command name, read it from `opencode auth --help`), so the secret is entered by you, interactively, and never passes through a script or a command line.

## 5. The server's unit (UNVERIFIED)

A user unit of `cirak-oc`, `~/.config/systemd/user/opencode.service`. Loopback bind, a private environment file, the same port as before:

```ini
[Unit]
Description=OpenCode server for the Cirak Bridge (own user, ADR-038 Q6 c)

[Service]
UMask=0077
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
* No `PrivateNetwork=`: the server must reach the model providers. No `ProtectHome=`: it works in its own home. Further hardening is a later slice, not a condition of H1.
* Start it from outside the new user's session: `systemctl --user --machine=cirak-oc@.host enable --now opencode` (`# root`). UNVERIFIED: that `--machine=...@.host` works on the host's systemd version.

## 6. Reaching it from the Bridge (UNVERIFIED)

* `harness.opencode.url` stays `http://127.0.0.1:4096`, the username and `OPENCODE_SERVER_PASSWORD_FILE` stay as they are. Both users share the host's loopback, so nothing in the Bridge changes.
* Any local user can connect to a loopback port; the Basic-auth password is what keeps them out, exactly as today.
* After the cut-over, as the Bridge's user: `cirak doctor`. Expect `ok  opencode reachable at http://127.0.0.1:4096 ...` and `ok  opencode user: ... runs as uid <cirak-oc's uid>, not the Bridge's own user`.
* The old server (the Bridge user's unit) must be **stopped first**: two servers cannot share the port, and a stopped old unit leaves its data directory untouched (the rollback in section 9 needs it).
  `systemctl --user stop opencode && systemctl --user disable opencode` (as the Bridge's user).
* **Existing sessions** live in the old data directory and are not visible to the new server: DESIGN-QUESTION 4.

## 7. The workspace roots, with minimum rights (UNVERIFIED; DESIGN-QUESTION 1)

The new user must write only inside `<roots>`, and the Bridge's user must keep reading what the agent writes. **ADR-038 H1 says the mechanism (a group or an ACL) is settled in the slice's own
design note; it is not settled here.** Both options give the same minimum:

| | Option G: a shared group | Option A: POSIX ACLs |
|---|---|---|
| Setup (`# root`, per root) | `groupadd cirak-ocws`; `usermod -aG cirak-ocws cirak-oc` and `usermod -aG cirak-ocws cirak`; `chgrp -R -P cirak-ocws <root>`; `chmod -R g+rwX <root>`; `chmod g+s` on every directory | `setfacl -R -P -m u:cirak-oc:rwX <root>`; `setfacl -R -P -d -m u:cirak-oc:rwX,u:cirak:rwX <root>` |
| Parents of a root | `cirak-oc` needs execute (search) only: `setfacl -m u:cirak-oc:--x <parent>` for each parent that is not world-searchable, or `chmod o+x` if you accept that | the same `--x` entries |
| What it gives that the other does not | one rule for new files (setgid), nothing to re-apply | the grant names one user; no new group exists |
| What goes wrong | the group also reaches anything else it owns; a member of the group is trusted with every root | the ACL **mask** can hide an entry (the H3 validation hit this: check `getfacl` shows `effective:rwx`); a copy or `mv` can drop default ACLs; a root created later needs the commands again |
| Both: never | no world-writable mode anywhere, no ACL entry or group membership on `<state>`, no access to `gh_dir`, `claude/`, the token files, the registry, the artifact directory or the templates file | |

**Root and the roots themselves.** A root is a tree the new user can write in, so a recursive command run by root over it meets links that user may have planted. Run the commands of this table **before the server first starts**, with `-P` (never follow a link; `chmod -R` skips links by itself) and on a root you own; to change a root the new user has already written to, change the root directory itself (not recursively) or the default ACL, and inspect the tree first. UNVERIFIED on the host's coreutils and ACL tools.

After either option (probe (d) below): the new user writes a file in a root and the Bridge's user reads it; the new user cannot list `<state>`.

## 8. Probes (UNVERIFIED; run after the cut-over, as `# root`, **never print a secret**)

Each probe has a **denial** and a **positive control**; a denial without its control proves nothing (a typo also fails).

| # | Denial (expected: `Permission denied` or `test` false) | Positive control |
|---|---|---|
| a | `id -nG cirak-oc` lists neither `cirak-wsx` nor a group that owns `<state>` | `id -nG cirak` lists the Bridge's groups |
| b | `runuser -u cirak-oc -- ls <state>` and `runuser -u cirak-oc -- test -r <token file>` fail | the same two as `runuser -u cirak --` succeed |
| c | `runuser -u cirak-oc -- ls <a gh_dir>` and `... ls <claude/ directory>` fail; the workspace daemon's socket, when W2 exists, is not reachable by it | the same as `cirak` succeeds |
| d | `runuser -u cirak-oc -- sh -c ': > <state>/.h1-probe'` fails with `Permission denied` (the new user cannot write the Bridge's state) | `runuser -u cirak-oc -- sh -c 'umask 077; : > <root>/.h1-probe'` **succeeds**, `runuser -u cirak -- test -r <root>/.h1-probe` succeeds (the Bridge's user reads what the agent wrote), and `runuser -u cirak-oc -- rm <root>/.h1-probe` removes the probe |
| e | `ss -ltn 'sport = :4096'` shows only `127.0.0.1:4096` | `cirak doctor` as the Bridge's user shows `opencode user: ... not the Bridge's own user` |

**A probe that lacks its control fails the slice.** A denial that does not hold (probe b or c succeeds) stops the migration: the user has a group or ACL it must not have; remove it before anything else.
(That the new user cannot read `<state>` is the whole point of H1; the doctor line only says whose uid listens, it proves nothing about file access.)

## 9. Rollback (UNVERIFIED)

1. `systemctl --user --machine=cirak-oc@.host disable --now opencode` (`# root`); then `loginctl disable-linger cirak-oc`.
2. As the Bridge's user: `systemctl --user enable --now opencode` (the old unit, whose data directory was left untouched). `cirak doctor` warns again that the server runs as the Bridge's own user: expected.
3. Remove what section 7 added: `setfacl -R -x u:cirak-oc <root>` (and the default entries `-d -x`), or `gpasswd -d cirak-oc cirak-ocws` and `gpasswd -d cirak cirak-ocws`.
4. Delete the second copy of the password as the user, never as root: `runuser -u cirak-oc -- rm -f ~/.config/cirak-oc/opencode.env`. `shred` is not a guarantee on a journaling or copy-on-write file system; the protection is the `0700` directory.
5. Keep `/var/lib/cirak-oc` until you have exported what you need (its sessions); `userdel -r cirak-oc` destroys them.

## 10. What the doctor and status line do, and do not

`cirak doctor` and `cirak status` read **`/proc/net/tcp` and `/proc/net/tcp6`** (the kernel's tables, bounded to 2 MiB, nothing executed, no file of the server opened), find the **listening** sockets on the
port of `harness.opencode.url` that match its loopback address (or a wildcard), and compare the owning uid with the Bridge's own (`--from-unit`: the unit's account).
It is a **warning**, not a refusal. It says nothing about a server on another host, in another network namespace or in a container, about a URL that is not loopback, or about a table it cannot read; each of those
is an `ok` line that says the check was not made. It is **not** a proof of confinement: the probes of section 8 are.

**What the reader matches, and what it does not (every case fails open: the line says the check was not made, never a wrong "another user").** For an IPv4 URL it matches only `127.0.0.1` (and the wildcard `0.0.0.0`) in `/proc/net/tcp`
and the IPv6 wildcard in `/proc/net/tcp6`; any other `127.0.0.0/8` address (for example `127.0.0.2`) is not matched, and there is no IPv4-mapped listener (`::ffff:127.0.0.1`) match in `tcp6`. The address columns are hexadecimal in the
kernel's byte order, read as little-endian (right for amd64 and arm64; a big-endian host is not exercised). For `localhost` both families are read. A table over 2 MiB, a row that does not parse and a missing `tcp6` are skipped or read as
"no listener seen".

## DESIGN-QUESTIONs (maintainer)

1. **How is the workspace root shared (section 7): a group or ACLs?** ADR-038 H1 defers it to this note. Option G is one rule and the setgid bit, but a group is a standing grant; option A names one user per root but the mask and
   copies can silently remove it. Not decided here; the probes work with either.
2. **The new user's name and the unit's scope.** `cirak-oc` and a lingering **user** unit are the proposal of the task; a system unit (`User=cirak-oc` in `/etc/systemd/system`) avoids lingering and `--machine=` but puts a unit
   under `/etc`, which the Bridge's own installer never does. Which one is the standard?
3. **The OpenCode data check (task #1090) covers the Bridge user's data directory.** After H1 the real data is in `cirak-oc`'s home, which the Bridge cannot read by design, so the doctor sees a missing directory and says only
   "a remote OpenCode server". Should the doctor learn the new user's data path (an `--opencode-home`-like setting), or stay blind and rely on the section 4 `stat` check?
4. **Existing OpenCode sessions.** They are in the old user's database. The new server starts empty. Copying `opencode.db*` (server stopped, WAL checkpointed) carries every session and message to a database the old user no longer owns; leaving
   them keeps the Bridge's registry pointing at sessions the new server does not have. Migrate, or start clean?

5. **Exit status of `cirak doctor`.** While the OpenCode server still runs as the Bridge's uid (every install today, until H1 is applied) the new line is a warning, so `cirak doctor` ends `result: warnings (exit 1)`. ADR-038 H1 says only that `config check` /
   `doctor` refuse a provider other than `host` while the server's uid is the Bridge's uid ("a proposed check, settled when the slice is written"); CONTRACTS says exit `1` is "warnings or unverified items"; nothing in this repository treats exit `1`
   as a failure. A host that uses `doctor` as a health check will see a standing exit 1. Options, **not decided here**: (a) keep it (the warning is the point); (b) a `doctor.acknowledge` token for this warning (an extension of ADR-032 S1, D54 Q5, whose only token today is
   `shared_account`); (c) `ok`/UNVERIFIED until H1 is merged, then a warning.

## UNVERIFIED, in one list

The `useradd` and `loginctl` behaviour on the host's distribution; that `systemd --user` runs for a `nologin` lingering account; `systemctl --user --machine=...@.host`; the variable names and flags of `opencode serve`
and `opencode auth login`; that OpenCode honours `UMask=0077` for its database files; ACL mask and default-ACL behaviour on the workspace file system; the doctor line against a real `/proc/net/tcp` (it was exercised only with fake tables).
