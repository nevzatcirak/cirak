# ADR-028: native Windows support for Cirak (research and proposal)

Date: 2026-11-29. Status: **PROPOSED** (needs the maintainer's answers to the questions of section 9 before it can be
accepted under D19). It follows **maintainer decision D36 (2026-11-29)**: plan native Windows support for v0.2 or later;
v0.1 stays Linux (supported), macOS (experimental) and Windows through WSL2; **no security guarantee is weakened to make
Windows work, and where an equivalent does not exist the feature is off on Windows and says so.**

This ADR changes no code and amends no accepted ADR. When it is accepted it amends **ADR-026 section 1.2** (the platform
table: "windows/amd64 does not compile"), the Windows sentence of the targets list in **ADR-026 section 3.1**, and the
npm wrapper of **ADR-026 section 4.3**; nothing else. It keeps ADR-006, 009, 010, 011, 014, 019, 021, 022, 023, 024 and 025
as they are: a Windows build must satisfy the same invariants, or the feature is off.

**One later amendment is named in advance.** Slice W5 (the Windows admin endpoint, section 2.3) is **not** part of the
first Windows release; if and when it is accepted it **amends ADR-020** (the peer rule `:79-80`, the authorization row
`:200`, the audit `principal` field `:225`, the wiring note `:252`) and **`docs/CONTRACTS.md`** (`:733`, `:860`) by adding
a Windows form next to the Linux `SO_PEERCRED` / `admin:uid=<n>` text, in that slice's own PR and with the maintainer's
acceptance. Until then ADR-020 and CONTRACTS are unchanged and the admin endpoint is off on Windows.

Evidence labels. **V** = verified on 2026-11-29 from the cited source (Microsoft Learn pages fetched as text, the local
go1.27.2 `go doc` and GOROOT source, the `golang.org/x/sys@v0.41.0` module source, this repository at `main`: measured at `8baed13`, re-checked at `3de7fb0`, which adds only README and QUICKSTART text).
**U** = **UNVERIFIED**: no Windows host was available to this research, so every runtime behaviour on Windows is U until
the acceptance evidence of section 8 exists. Sources are listed once, at the end (S1 to S26).

## 0. Measured starting point (measure first)

`GOOS=windows GOARCH=amd64 go build -gcflags=-e ./...` at `8baed13` with go1.27.2 (V, cross-compile only):

| Package | Failing symbols | Where |
|---|---|---|
| `internal/config` | `syscall.O_NOFOLLOW` | `internal/config/file.go:59` |
| `internal/overlay` | `syscall.Flock`, `LOCK_EX`, `LOCK_NB`, `syscall.Stat_t` (x3) | `internal/overlay/overlay.go:182, 236, 241, 406` |
| `cmd/cirak` | `syscall.O_NOFOLLOW` (two sites) | `cmd/cirak/initfs.go:24` (`createExclusive`) and `:116` (`readNoFollow`) |

ADR-026 section 1.2 named only the first-failing file (`overlay.go:182`) because the compiler stops at the first failing
package; with those patched in a scratch copy (all five sites above, including **both** `initfs.go` sites) **nothing else in
production code fails to compile, for windows/amd64 and windows/arm64** (V). `go vet`
of the tests fails in four more files, all test-only: `internal/lifecycle/authz_test.go` (`syscall.Mkfifo`),
`internal/adapters/claudecode/runner/group_test.go` (`syscall.Kill`), `cmd/cirak/init_support_test.go` (`syscall.Umask`)
and `internal/dashboard/sweepc_test.go` (`setPostBindHookForTesting`, defined only in `listen_linux.go:91`). darwin builds
and builds clean (V; `go vet` was not run for darwin).

The repository already has the pattern a Windows port must keep: **`*_other.go` stubs that fail closed** instead of a
weaker fallback (`internal/config/owner_other.go`: unknown owner means refusal; `internal/admin/socket_other.go`;
`internal/dashboard/listen_other.go`; `internal/execution/ownership_other.go`;
`internal/lifecycle/{owner_other,readfile_other}.go`; `internal/repository/storage_other.go`;
`internal/adapters/claudecode/{configfile_other,fs_other,history_other}.go`, `runner/spawn_other.go`;
`cmd/cirak/{credential_other,fsinfo_other,tty_other}.go`). A Windows implementation replaces a stub only with a verified
equivalent; otherwise the stub stays and the feature reports why it is off.

`golang.org/x/sys v0.41.0` is **already a direct dependency** (`go.mod:8`; used by seven `unix` files). Its `windows`
subpackage is in the same module, so a port adds **no module to `go.mod`** (section 7).

## 1. Principles of the port

1. **Same invariants, other primitives.** Owner-and-mode checks become owner-SID-and-DACL checks; descriptor-relative
   opens stay `os.Root`; the single writer stays one exclusive lock; the admin boundary stays one named principal.
2. **Fail closed, say so.** A rule that cannot be evaluated (unknown owner, unreadable DACL, unsupported object) is a
   refusal with a message, never a pass. A feature without an equivalent is off, and `doctor`, `config check` and the
   start-up line say "off on Windows: <reason>".
3. **No new authority and no new secret.** No second account's password, no `LocalSystem`, no new network listener.
4. **Nothing is applied for the operator.** `init` and `doctor` keep their rules: `init` writes only where it can write
   and prints the rest; it never runs `sc.exe`, `icacls` or PowerShell for the operator (the Windows form of "never runs
   `systemctl`").
5. **Every Windows claim is U until a Windows host proves it** (section 8).

## 2. Unix dependency by dependency

For each: current code (file:line at `3de7fb0`; the cited files are unchanged since `8baed13`), the Windows equivalent with sources, recommendation, test plan.

### 2.1 Secret and config files (`0600`, owner, no follow)

**Current.**
- `internal/config/file.go:38-66` (`ReadChecked`, called by `Load` at `:18`): `Lstat`; regular file; no setuid/setgid/sticky and `Perm() == 0o600` (`:45`);
  owner is the process user via `ownerOf` (`:48`, `owner_unix.go`; `owner_other.go` refuses); parent not group or world
  writable (`:56`); open with `O_NOFOLLOW|O_NONBLOCK|O_CLOEXEC` (`:59`) and `os.SameFile` between the inspected and the
  opened entry (`:66`).
- `cmd/cirak/secret.go:25-34` (`readSecret`): regular file, `Perm()&0077 == 0` unless the path is a systemd credential
  (`credential_linux.go:13` `systemdCredential`).
- `cmd/cirak/initfs.go:24` (`createExclusive`): `O_WRONLY|O_CREAT|O_EXCL|O_NOFOLLOW`, mode set at creation, then
  `Chmod` (`:34`); callers `init.go:803-829, 914 (Mkdir 0o700), 1004`.

**Windows facts.**
- `os.FileMode` carries almost no security on Windows: `os.Chmod` uses only the `0o200` bit (read-only attribute) (V, S1
  `go doc os.Chmod`), and `os.Chown` always fails with `syscall.EWINDOWS` (V, S1 `go doc os.Chown`). So the mode test
  `Perm() == 0o600` would be **true or false for the wrong reason**: it must not be ported; it is replaced by a DACL check.
- A DACL, owner and protection flag are read with `windows.GetNamedSecurityInfo(path, SE_FILE_OBJECT,
  OWNER_SECURITY_INFORMATION|DACL_SECURITY_INFORMATION)` or, on an open handle, `windows.GetSecurityInfo` (V, S2: both
  exist in x/sys v0.41.0); `sd.Owner()`, `sd.DACL()`, `sd.Control()` give the owner SID, the ACL and the control bits
  (`SE_DACL_PROTECTED`) (V, S2 `security_windows.go:1185-1252`); `windows.GetAce` walks the ACEs (V, S2). Writing:
  `windows.SetNamedSecurityInfo(..., PROTECTED_DACL_SECURITY_INFORMATION, owner, nil, dacl, nil)` with a DACL built by
  `windows.ACLFromEntries` or `BuildSecurityDescriptor` (V, S2). Microsoft documents that setting a DACL propagates
  inheritable ACEs to existing children (V, S3), so the directory DACL is set **before** children are created.
- `windows.AccessCheck` and `GetEffectiveRightsFromAcl` are **not wrapped** in x/sys v0.41.0 (V, grep of the module);
  see section 2.2 for what that means for `doctor`.

**Rule (recommended).** A secret or config file passes when, on a handle opened without following a reparse point:
(1) it is a regular disk file (`GetFileType == FILE_TYPE_DISK`), not a reparse point (`FileAttributeTagInfo`), link count
1 (`ByHandleFileInformation.NumberOfLinks`, V `types_windows.go:890`); (2) its owner SID is the service account SID **only** (the
analogue of "owned by the process user", `internal/config/file.go:48-50`, which has no root exception);
(3) its DACL has `SE_DACL_PROTECTED` (no inherited ACE) and its only **allow** ACE belongs to the service SID, with no
ACE for `Everyone`, `Users`, `Authenticated Users`, `SYSTEM`, `Administrators` or any other principal; (4) its parent
directory grants no write, append, delete-child, `WRITE_DAC` or `WRITE_OWNER` right to a principal outside the service SID (the
analogue of "not group or world writable"); (5) the handle is compared with the inspected entry (`os.SameFile` works on
Windows file indexes) to close the swap window (the analogue of `SameFile` at `file.go:66`).

**Strict is the recommendation; the relaxation is the maintainer's.** A relaxed form that also accepts `NT AUTHORITY\SYSTEM`
and `BUILTIN\Administrators` as owner and as allow ACEs (so that backup tooling and administrators can read the file) is
a **deliberate relaxation, not a Linux equivalent**: Linux config and secret files must be owned by the process user with
no root exception (`internal/config/file.go:48-50`; `readSecret`, `cmd/cirak/secret.go:25-34`). It is offered only as
the maintainer's choice (**Q1**). The lifecycle root rule is different on Linux and keeps a root-equivalent form: it
accepts "the service user **or root**" (`internal/lifecycle/config.go:343-345`), see 2.2.

**What `cirak init` writes.** The config directory, the config file, the token file and every backup are created with a
`SECURITY_ATTRIBUTES` carrying the protected DACL **at creation** (`windows.CreateFile` with `SecurityAttributes`, V S2),
the exact analogue of "mode set at creation, below a parent that is not group or world writable". `init` does not call
`icacls`. When the invoker is not the service account (the staged flow that exists today for `--service-user`,
`init.go` staging), it writes to a private staging directory and prints the command for an administrator. Default config
locations: `%ProgramData%\cirak\config.json` (the analogue of `/etc/cirak/config.json`) and a per-user file under
`os.UserConfigDir()`, which on Windows is the roaming `%AppData%`; a roaming profile is a bad home for a secret-adjacent
file, so the per-user path should be `%LocalAppData%\cirak\config.json` (**Q2**).

**systemdCredential.** No Windows equivalent: the function returns false and the token file must pass the rule above.

**Test plan.** Unit (cross-compiled and run on `windows-latest`): DACL with an `Everyone` ACE refused; an inherited ACE
refused; owner is another user refused; world-writable parent refused; symlink, junction and hard link refused; file
swapped after inspection refused; created files show the protected DACL; messages contain no value. Negative cases are
the same list as `internal/config/file_test.go` re-expressed for ACLs.

### 2.2 Workspace confinement (`os.Root`) and the lifecycle root ownership rule

**Current.** `os.OpenRoot` is used at `internal/security/policy.go:146`, `internal/security/lifecycle_root.go:22-24`
(probe at `:55-60`, finding F-H5-2) and `internal/overlay/overlay.go:218`; confined reads add `O_NOFOLLOW|O_NONBLOCK` and a
link-count check in `internal/lifecycle/readfile_linux.go:26-36` and `internal/repository/storage_linux.go`. The
lifecycle root rule (ADR-022 3.1, F-H5-1) is `internal/lifecycle/config.go:316-350`: absolute, canonical (no symlink
alias), a directory, **owned by the service user or root**, not `/`; `ownerOf` is `lifecycle/owner_linux.go`.

**Windows facts (V).** `os.Root` works on Windows: Windows file names cannot name reserved device names such as `NUL` or
`COM1` (V, S1 `go doc os.Root`). GOROOT `src/os/root_windows.go` (go1.27.2) opens each component with
`FILE_OPEN_REPARSE_POINT` (`:178, 222`), treats a symlink **and any other name-surrogate reparse point such as a
junction** as a link (`:231, 428-431`), and resolves links only inside the root; absolute link targets are not allowed (V,
S1). It does not prohibit crossing volume boundaries or mount points (V, S1 states this for all platforms).

**Gaps the port must close in Cirak code, not in `os.Root`.**
- No `O_NOFOLLOW` leaf semantics and no `O_NONBLOCK`: the Unix code refuses even an in-root symlink leaf and a FIFO.
  Windows: after `Root.OpenFile`, query `GetFileInformationByHandleEx(FileAttributeTagInfo)` and refuse any reparse
  point; require `FILE_TYPE_DISK` (named pipes and devices are not disk files).
- `Fstat` link count 1 becomes `NumberOfLinks == 1` (V).
- **Canonical path** (ADR-014, `ReasonRootNotCanon`): NTFS is case-insensitive, has 8.3 short names, `\\?\` prefixes,
  drive-letter case, UNC paths, alternate data streams (`name:stream`) and trailing dot or space. A canonical form needs
  `windows.GetFinalPathNameByHandle` (V, S2) on an opened handle, a case-insensitive comparison, rejection of UNC and
  non-local volumes (`GetDriveType == DRIVE_REMOTE`, V S2), and rejection of `:` in any component. ACL meaning is not
  defined on a remote share, so remote roots are refused.
- **Ownership rule (F-H5-1/2).** "Owned by the service user or root" becomes "owner SID is the service account SID,
  `BUILTIN\Administrators` or `NT AUTHORITY\SYSTEM`". The F-H5-2 probe (`openRoot` as the service user, so a root the
  service cannot read refuses at start) is portable as is (it is `os.OpenRoot`). The **doctor's `accessAs`** evaluation
  of another account's rights (`cmd/cirak/unitsvc.go`, stat only, no setuid) has no Windows library call (`AccessCheck`
  and `GetEffectiveRightsFromAcl` are not in x/sys v0.41.0): either implement a small DACL evaluator in Go (allow and
  deny ACEs in canonical order, group membership from the account's token groups) or print "UNVERIFIED: not evaluated"
  for another account. Recommendation: the second, with the start-time probe doing the real check; the evaluator is a
  later, separately reviewed slice (**Q6c**).

**Recommendation.** Lifecycle (create/list_catalog/archive) is the riskiest feature on Windows: it needs the whole
section 2.1 rule, the canonical-path work above, and the overlay lock (section 2.3). It is **off on Windows in the first
release** and says so (slice W8 later). Read-only supervision uses `os.Root` for roots, which is available now.

**Test plan.** `os.Root` escape attempts through `..`, an absolute link, a junction pointing outside, a symlink pointing
outside, `NUL`/`COM1` names, an alternate data stream, a short 8.3 alias of the root, a case variant of the root, a UNC
root; all must be refused. Owner-SID cases for the lifecycle root (service, Administrators, SYSTEM accepted; another
user refused).

### 2.3 Admin socket, peer identity and the ADR-020 fence

**Current.** `internal/admin/socket_linux.go:17-70`: the directory must be owned by the service uid with mode `0700`
(`:32`), the socket is `0600` (`:50`), and **`SO_PEERCRED`** gives the peer uid (`:58-70`). `internal/admin/admin.go:224-230`
**refuses** a peer whose uid is not the service uid (`FORBIDDEN "peer is not the service user"`); `:168` records it in the
audit line. The ADR-010/020 fence is the single-writer lock (`internal/execution/ownership_linux.go:18-65`: a private
directory owned by the service user, one `flock(LOCK_EX|LOCK_NB)` per session lock file, regular, mode `0077 == 0`,
`Nlink == 1`, never unlinked) plus the in-memory guard released only through the admin socket.

**Windows facts.**
- AF_UNIX exists on Windows (introduced in Insider build 17063, Windows 10 1803) with pathname sockets; the socket file is
  an NTFS reparse point. **There is no ancillary data** (no `SCM_CREDENTIALS`, no fd passing) and no `socketpair` (V, S4).
  x/sys v0.41.0 has `SockaddrUnix` but **no `SO_PEERCRED` and no peer-PID option** (V, S2). The Microsoft Winsock IOCTL
  page fetched for this research (S5) lists no AF_UNIX peer-identity ioctl. So AF_UNIX on Windows gives **no documented
  way to learn who connected**; the only fence would be the directory DACL (the Linux code has that fence too, but
  `admin.go:224` does not rely on it alone).
- Named pipes can carry the same fence in the kernel: `CreateNamedPipe` takes a `SECURITY_ATTRIBUTES` security
  descriptor, `PIPE_REJECT_REMOTE_CLIENTS` rejects network clients and `FILE_FLAG_FIRST_PIPE_INSTANCE` fails if the name
  already exists, which prevents a squatter (V, S6; constants in x/sys `types_windows.go`). `GetNamedPipeClientProcessId`
  returns the client PID (V, S2, S7; Microsoft's remark for Windows 10 1709 limits pipes to an app container in one
  configuration); a PID is **not a stable principal** (it is reused) and is not used as one. `ImpersonateNamedPipeClient` can reveal the client token, but it
  acts on the last message read, a failure leaves the **server thread unimpersonated and running as the server**, and a
  privileged server must not proceed on failure (V, S8); it is **not exported by x/sys v0.41.0** (V), so it would be a
  `windows.NewLazySystemDLL("advapi32.dll")` call.

**Operator path (the P2 found by reviews #626 and #628).** A pipe whose DACL grants only the service SID
(`NT SERVICE\cirak`) has **no actor that can present that SID**: on Linux the operator runs `sudo -u <service user> cirak
admin release-guard` (`docs/deploy/H5_RUNBOOK.md:224`, `ORPHAN_MESSAGE_RECOVERY.md:230`) and `internal/admin/admin.go:224-230`
accepts only that uid (root is refused); a virtual account has no password, so there is no documented `runas` equivalent
(U), and `sc.exe control` user-defined codes carry no payload for a session, execution and ticket. Adding
`BUILTIN\Administrators` to the DACL is rejected: it is a root-equivalent bypass the Linux design does not have.

**Recommendation (revised after the reviews).**
1. **First Windows release: the admin endpoint is off.** `internal/admin/socket_other.go` stays the fail-closed stub, so
   `cirak admin release-guard` says "off on Windows" and `doctor` says so. ADR-020's recovery without restart is then
   unavailable on Windows: an `unknown` execution is cleared by restarting the service, under the existing ADR-010 rules
   (the Linux situation before ADR-020). This adds no authority, needs no unverified primitive and touches neither ADR-020
   nor CONTRACTS.
2. **Later slice W5 (only after E-W4 and the answers to Q4, Q13 and Q14):** a named pipe `\\.\pipe\cirak-admin`, created with
   `FILE_FLAG_FIRST_PIPE_INSTANCE` and `PIPE_REJECT_REMOTE_CLIENTS`, with a DACL granting `GENERIC_READ|GENERIC_WRITE` to
   **exactly two SIDs: the service SID and a dedicated local group `CirakAdmins`** (created by an administrator with
   printed commands, **empty by default, no implicit members; `BUILTIN\Administrators` is not in the DACL**). The kernel
   enforces who may connect. The operator path is a member of `CirakAdmins` running `cirak admin release-guard` as
   themselves: **no password secret and no root-equivalent bypass** (an administrator who adds themselves to the group makes
   an explicit, auditable membership change, the Windows analogue of root running `sudo -u <service user>`). The server
   then reads the connecting token's user SID with `ImpersonateNamedPipeClient`, `OpenThreadToken`,
   `GetTokenInformation(TokenUser)` and `RevertToSelf` (a small reviewed `windows.NewLazySystemDLL("advapi32.dll")`
   wrapper; **every error closes the connection before a request is read and never leaves the thread impersonating**, S8).
3. **Principal and audit.** On Windows the audit `principal` is **`admin:sid=<SID string>`** (the connecting token's user
   SID, a stable identifier; `admin:sid=unknown` if it cannot be read); Linux stays `admin:uid=<n>`. **A PID is not a
   stable audit principal and does not appear in the line** (ADR-020's audit fields are a closed list). The W5 PR amends
   ADR-020 (`:79-80`, `:200`, `:225`, `:252`) and CONTRACTS (`:733`, `:860`) to add the Windows form; that amendment needs
   the maintainer's acceptance (Q14). AF_UNIX is **not used** for the admin boundary on Windows. The `peerUID`
   abstraction becomes `peerIdentity` returning the SID string.

**Fence.** `execution.AcquireOwnership` uses one `LockFileEx(LOCKFILE_EXCLUSIVE_LOCK|LOCKFILE_FAIL_IMMEDIATELY)` on a
fixed byte of each session lock file (x/sys `LockFileEx`, constants at `syscall_windows.go:67-68`, V S2). Microsoft
documents that an exclusive byte-range lock denies other processes read and write access to the range, that locks cannot
overlap, and that **the OS releases locks when a process terminates, but the timing depends on system resources** (V,
S9). Consequences: (a) the lock is mandatory rather than advisory, which is stronger; (b) a writer restarted right
after a crash may see "writer ownership unavailable" for a short time, which fails closed (the same outcome as today's
refusal) and the operator retries; the doc must say so. The private-directory rule becomes the DACL rule of 2.1 and
`Nlink == 1` becomes `NumberOfLinks == 1`. Opening the lock file **without `FILE_SHARE_DELETE`** also prevents another
process from replacing it while held (the analogue of "never unlink a lock file"). `overlay.go:182` uses the same
lock; `overlay.go:236, 241, 406` (`Stat_t` owner, `Nlink`, `Ino`) become `ByHandleFileInformation`
(`NumberOfLinks`, `FileIndexHigh/Low`) and the owner-SID rule.

**Test plan.** Pipe (slice W5, after E-W4; nothing to test while the endpoint is off except that `release-guard` and `doctor`
say so): a member of `CirakAdmins` connects (allowed, principal `admin:sid=<their SID>`); the service SID connects
(allowed; exercised by a service-hosted self-test, because the service is the only actor presenting that SID); a user who
is not a member, **including an Administrator**, is denied; a remote client is rejected; a pre-created pipe name makes
the service refuse to start; an impersonation failure closes the connection before a request is read and leaves no
impersonation; the audit line carries the SID principal and no PID. Locks: two writers on one lock file (second
fails), a writer killed then restarted (bounded retry, never two writers), lock file replaced while held (blocked by
sharing mode), link count 2 refused.

### 2.4 Dashboard socket

**Current.** `internal/dashboard/listen_linux.go:33-100`: a unix socket in a directory owned by the service uid with mode
`0700`, socket owner checked, re-checked after bind (`recheckAfterBind:100`); `listen_other.go` already says
"CIRAK_DASHBOARD_SOCKET is supported on Linux only; use CIRAK_DASHBOARD_ADDR with a loopback address".
`docs/deploy/DASHBOARD.md:28-33` defines the TCP form: host exactly `127.0.0.1` or `::1`, `Host` allowlist, `Origin`
refused. The unix form has no token because the `0700` directory is the fence.

**Windows.** The CSP, the `Host` allowlist, the `Origin` refusal and the read-only routes are platform independent
(`internal/dashboard`) and unchanged. The socket form needs a fence equal to `0700`: an AF_UNIX socket in a directory
whose protected DACL grants only the service SID means other users cannot traverse to the socket path. Whether
**connect** is gated by the directory DACL (and by the socket file's own DACL) on current Windows builds is **U** (the
Microsoft devblog says "Communication over unix sockets can be secured by controlling the file (or directory) permissions on
the pathname sockets (or the parent directory)", S4, which supports the design, but no page fetched here shows the
connect-time check on a current build). The TCP loopback form is
reachable by every local account on any OS; on Linux it is already the documented weaker form, so offering the same
form on Windows is parity, not a weakening.

**Recommendation.** First Windows release: **TCP loopback form only**, exactly as `CIRAK_DASHBOARD_ADDR` works on Linux,
with `doctor` printing that the unix-socket form is off on Windows and why. The AF_UNIX-in-DACL-directory form is a later
slice that ships only if the section 8 evidence (E-W4) shows another user cannot connect. SSH forwarding in
`DASHBOARD.md` is a client-side recipe; its Windows OpenSSH server behaviour for forwarding to an AF_UNIX target is U.

**Test plan.** `listen_windows.go` keeps refusing `CIRAK_DASHBOARD_SOCKET` with a clear message until E-W4; the existing
TCP tests run on `windows-latest`; E-W4 (maintainer-run): two local users, the second must fail to connect to the socket.

### 2.5 Service management, account and credential storage

**Current.** `packaging/cirak.service`: `User=cirak`, `LoadCredential=token:/etc/cirak/token`,
`Environment=CIRAK_TOKEN_FILE=%d/token`, `RuntimeDirectory=`, `StateDirectory=`, `ProtectSystem=strict`,
`ProtectHome=true`, `NoNewPrivileges=true`, `Restart=no` (ADR-010: a crash restart would start a new writer lifetime
without the fence). `cmd/cirak/init.go` / `initservice.go:12-30, 277-282` render a unit or a plist and **print** the
reload and start commands. `doctor` has one `exec.CommandContext`, `systemctl show` (`doctor.go:599`), and
`cmd/cirak/unitsvc.go` evaluates ownership as the unit's `User=`. `cmd/cirak/main.go:186` stops on `os.Interrupt` and
`SIGTERM`.

**Windows facts.**
- A service process is written with `golang.org/x/sys/windows/svc` (`svc.Run`, `svc.IsWindowsService`, `Handler`,
  `AcceptStop`) (V, S2); `x/sys/windows/svc/mgr` talks to the Service Control Manager in process (V, S2: `OpenSCManager`
  and the `mgr` package exist). The SCM logs on the service account and attaches its token to the process (V, S10).
- Account options: the special accounts `LocalService`, `NetworkService`, `LocalSystem` (V, S10) or a **virtual account**
  `NT SERVICE\<name>`: a managed local account, no password to manage, network access by the computer account (V, S11).
  `LocalSystem` is excluded (full machine authority). `LocalService` is shared by every service that uses it, so another
  service's compromise reaches Cirak's secrets; a per-service virtual account gives the isolation `User=cirak` gives on
  Linux. Creating a service with `obj= "NT SERVICE\cirak"` and no password is U on a real host.
- Credential storage: a **file with the section 2.1 DACL** is the direct analogue of `/etc/cirak/token` read by systemd.
  **DPAPI** `CryptProtectData` is tied to the logon credentials of the encrypting user and the same computer, and with
  `CRYPTPROTECT_LOCAL_MACHINE` **any user on the machine can decrypt** (V, S12): the machine flag is a weakening and is
  refused; the user form for a virtual account is U. **Credential Manager** `CredWrite` associates a credential with the
  current **logon session**; network logon sessions have none (V, S13): whether a service account's set is usable is U
  (and `CredRead` is not wrapped in x/sys v0.41.0).

**Recommendation.**
- Service `cirak` runs as `NT SERVICE\cirak` (**Q3**). `init --install-service` on Windows **prints** the exact
  `sc.exe create`, `sc.exe failure` and `sc.exe start` commands (never runs them), the same stance as for `systemctl`; the
  exact `sc.exe` syntax is **U** (no Microsoft page for it was fetched here) and is checked in E-W1.
- `Restart=no` becomes "no recovery actions": `sc.exe failure cirak reset= 0 actions= ""` (printed; its syntax and effect
  are **U**), and `doctor` reads the
  recovery configuration through `mgr.Service` (in process, no exec), so Windows needs **zero** `exec` calls in `doctor`
  (the one-exec rule of `doctor.go:599` becomes zero exec).
- The token is a file under `%ProgramData%\cirak\` with the 2.1 DACL; `RuntimeDirectory`/`StateDirectory` become
  `%ProgramData%\cirak\{run,state,writer-locks}` created with the protected DACL before use. DPAPI and Credential Manager
  are **later options** that need E-W3 evidence and never `CRYPTPROTECT_LOCAL_MACHINE`.
- `doctor --from-unit` has no Windows meaning; `doctor --service <name>` (a later slice) reads the SCM configuration:
  account SID, start type, recovery actions, binary path, and evaluates the section 2.1/2.2 rules as that SID.
- Interactive prompts (`tty_linux.go`: `stdinIsTerminal`, `readPasswordNoEcho`) use `windows.GetConsoleMode` /
  `SetConsoleMode` with `ENABLE_ECHO_INPUT` (V, S2); no new module (`x/term` is not needed).
- Start-up stop: console Ctrl+C reaches `os.Interrupt` in `signal.NotifyContext` (supported on Windows); a service stop
  arrives as `svc.Stop` and cancels the same context; `SIGTERM` is defined but never delivered on Windows.

**Test plan.** `svc` handler unit tests with a fake `svc.Handler` driver; `init` prints (never runs) the commands; a
rendered-command golden test; `doctor` against a fake SCM interface; E-W1 service run as a virtual account on a Windows
VM (maintainer evidence).

### 2.6 Harness integration

**OpenCode.** The OpenCode docs say it **can run directly on Windows** but **recommend WSL** (V, S14). Which behaviours the
tested 1.19.4 has on native Windows is **U**: H1 evidence is Linux only. Cirak talks to OpenCode over loopback HTTP, which
is platform independent; the supported Windows matrix is "the OpenCode version that passes the section 8 smoke".

**Claude Code CLI.** Native Windows is supported (PowerShell; Git for Windows optional) and **sandboxing is not supported
on native Windows**, only on WSL 2 (V, S15 table). ADR-021's isolation (a non-root OS user behind a root-owned wrapper
using `sudo -n -u`, `runner/spawn_linux.go:12-40`, with the R6 hostile-root evidence) has **no verified Windows
equivalent**: there is no `sudo`; `syscall.SysProcAttr.Token` can start a process with a token (V, S1 `go doc
syscall.SysProcAttr` on windows) but obtaining a second account's token needs that account's credentials, a new secret.

**Signals and interrupt.** `os.Process.Signal(os.Interrupt)` is **not implemented on Windows** (V, S1). The runner today uses
`Setpgid` (`spawn_linux.go:45`) and `syscall.Kill(-pgid, SIGINT|SIGTERM)` (`:86-88`) and a liveness probe
`Kill(-pgid, 0)` (`:103`) under ADR-021 section 4 (SIGINT, bounded wait, SIGTERM, bounded wait, **never SIGKILL**).
Windows has `CREATE_NEW_PROCESS_GROUP` plus `GenerateConsoleCtrlEvent(CTRL_BREAK_EVENT, groupId)`; `CTRL_C_EVENT` cannot
be sent to a group, the target must share the caller's console, and a service has no console (V, S16); job objects
enumerate members (`QueryInformationJobObject(JobObjectBasicProcessIdList)`, V S2) for the empty-group probe, but
**`TerminateJobObject` and `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE` are kills** and ADR-021 forbids them. `interrupt_execution`
for **OpenCode** is an HTTP abort and is unaffected.

**Recommendation.** On Windows, **OpenCode supervision is on; the Claude Code adapter is off** and says "off on Windows:
no verified isolation equivalent to ADR-021's wrapper and no SIGINT/SIGTERM semantics" (**Q6a**). `runner/spawn_other.go`
already fails closed, so nothing new is needed beyond the message. The adapter is not planned until a separate ADR
addresses an isolation boundary Microsoft documents (and Claude Code supports natively).

### 2.7 Release

**Current.** `.goreleaser.yaml:23-28` builds `linux` and `darwin` for `amd64` and `arm64`; `install.sh` is POSIX `sh`
(`uname -s`); ADR-026 section 4.3 defines the npm wrapper and its `cirak-<os>-<cpu>` packages.

**Plan.**
- GoReleaser: add `windows` to `goos` for `amd64` and `arm64`; archive `format_overrides` with `goos: windows`,
  `formats: ["zip"]` (V, S17). Cross-compiling from Linux works (section 0), so the **independent-rebuild gate
  (ADR-026 section 3.1) stays Linux-hosted**; whether the PE output is byte-reproducible with `-trimpath`/`-buildid=` is U
  and is a gate before shipping (E-W5).
- Signing: the `checksums.txt` cosign bundle (ADR-026) is unchanged and covers the zip. **Authenticode** is the Windows
  trust signal for the `.exe`: **SignPath Foundation** provides free signing for open-source projects and vouches that the
  binary was built from the repository (V, S18; acceptance conditions U); **Microsoft Artifact Signing** is a fully
  managed service (V, S19; price and eligibility U). Unsigned zip plus cosign is a valid first step if the maintainer
  prefers (**Q7**); SmartScreen reputation warnings are then expected (S20, general statement; the effect on this binary
  is U).
- Channels: **winget** (GoReleaser has a `winget` publisher, S21; a pull request to `microsoft/winget-pkgs` runs an
  automated validation and a **manual moderator review**, V S22; portable-zip installer support is U) and **Scoop** (a
  bucket repository, V S21). **npm**: platform packages `@nevzatcirak/cirak-win32-x64` and `-arm64` with
  `"os": ["win32"]` and `"cpu"` (V, S23); the launcher's "forward signals" rule of ADR-026 section 4.3 must be restated for
  Windows (Node cannot deliver SIGTERM; U). `install.sh` stays POSIX; a PowerShell `install.ps1` would be a new script
  with the same sha256-always and cosign-when-present rules and is **out of the first slice** (zip plus winget/Scoop first).

**Test plan.** `releasecheck` tests extended: windows entries present in the archive list, zip format, no `install.sh` for
Windows; the existing "no accidental publication" checks apply unchanged.

### 2.8 Dependencies

`golang.org/x/sys` is already required (`go.mod:8`, v0.41.0) and is a Go-team module; the port uses only its `windows`,
`windows/svc` and `windows/svc/mgr` packages, so **no new module** enters `go.mod` or `go.sum`. APIs found in v0.41.0 (V):
`GetNamedSecurityInfo`, `SetNamedSecurityInfo`, `GetSecurityInfo`, `ACLFromEntries`, `BuildSecurityDescriptor`,
`SECURITY_DESCRIPTOR.{Owner,DACL,SetDACL,Control}`, `GetAce`, `CreateFile`, `GetFileInformationByHandleEx`
(`FileAttributeTagInfo`), `ByHandleFileInformation.NumberOfLinks`, `GetFinalPathNameByHandle`, `GetDriveType`,
`LockFileEx`, `CreateNamedPipe`, `GetNamedPipeClientProcessId`, `GetConsoleMode/SetConsoleMode`,
`CryptProtectData`, `QueryInformationJobObject`, `GenerateConsoleCtrlEvent`, `svc.Run`, `OpenSCManager`, `mgr`.
**Not found** (V): `AccessCheck`, `GetEffectiveRightsFromAcl`, `ImpersonateNamedPipeClient`, `CredRead/CredWrite`,
`SO_PEERCRED` or a peer-PID socket option. A call to one of these goes through `windows.NewLazySystemDLL` in one small
reviewed file; the recommendation avoids needing any of them in the first release.
A **stdlib-only** alternative does not exist for DACLs or services (`syscall` has `SecurityAttributes` but no
descriptor or ACL API). `CGO_ENABLED=0` stays; no `golang.org/x/term`.

## 3. Options

| | A: full native | B: partial native | C: WSL2 only |
|---|---|---|---|
| Core supervision (list, read, send, status, result, interrupt) of OpenCode | yes | **yes** | yes (Linux build) |
| Config/secret DACL rules, `init`, `doctor`, Windows Service | yes | **yes** | n/a (Linux inside WSL2) |
| Remote mode (TLS, bearer) | yes | **yes** | yes |
| Lifecycle (create, overlay, archive) | yes | **off** (later slice) | yes |
| Claude Code adapter | would need new isolation ADR | **off** | yes (Linux runs it; sandbox supported on WSL 2, S15) |
| Admin endpoint (`release-guard`) | named pipe (W5) | **off at first**, W5 later | yes (Linux) |
| Dashboard | socket + TCP | **TCP loopback only** | Linux forms |
| New code | largest | medium | none (docs only) |
| Security risk | highest | contained, every off feature fails closed | none new |

**Recommendation: B for v0.2, then widen by evidence.** C is the v0.1 answer and stays valid afterwards: WSL 2 runs a real
Linux kernel in a lightweight VM (V, S24), so the Linux build and every Linux invariant apply unchanged; **how Claude
Chat's remote connector reaches a WSL 2 listener, and how OpenCode on the Windows host is reached from WSL 2, are U**
(**Q11**).

## 4. Slices (each: one branch, one PR, RED-first, B reviews, A second)

| Slice | Content | Effort (working days, one agent) |
|---|---|---|
| W0 | Build tags and stubs so `GOOS=windows go build ./...` and `go vet` (tests included) are clean (all five production sites of section 0, both `initfs.go` ones included); a `windows` cross-compile step in "Go checks" | 1 |
| W1 | `internal/winacl`: open without following reparse points; read owner/DACL/protection; ACE classification; create with protected DACL; tests incl. negatives; **re-tags** `internal/config/owner_other.go`, `internal/lifecycle/owner_other.go`, `cmd/cirak/fsinfo_other.go` | 5 |
| W2 | `internal/config`, `readSecret`, `createExclusive`/`readNoFollow`/`init` on `winacl`; default locations; `init` prints the staged commands; **re-tags** `cmd/cirak/credential_other.go`, `tty_other.go` | 4 |
| W3 | writer lock (`LockFileEx`), overlay lock/stat, `execution.AcquireOwnership`; **re-tags** `internal/execution/ownership_other.go` | 3 |
| W4 | service: `svc.Run` entry, `init --install-service` Windows rendering (printed), `doctor` via `mgr`, recovery check | 5 |
| W5 | **(later; the admin endpoint is off on Windows until E-W4 and Q4/Q13/Q14)** admin named pipe with the service SID and `CirakAdmins` DACL, `peerIdentity` returning `admin:sid=<SID>`, `release-guard` client over the pipe; **amends ADR-020 and CONTRACTS** (section 2.3); **re-tags** `internal/admin/socket_other.go` | 4 |
| W6 | dashboard Windows policy (TCP only, message), docs (`listen_other.go` keeps its `!linux` tag: the unix socket stays off) | 1 |
| W7 | release: GoReleaser windows, zip, Authenticode (per Q7), winget/Scoop/npm per Q8, reproducibility gate | 5 |
| W8 | (later) lifecycle on Windows: canonical-path, owner-SID rule, `doctor` evaluator, overlay; **re-tags** `internal/lifecycle/readfile_other.go`, `internal/repository/storage_other.go` | 6 |
| W9 | (not planned) Claude Code adapter | needs its own ADR |

**Re-tagging rule (every slice).** Each `*_other.go` stub is tagged `//go:build !linux` or `!unix`; a slice that adds a
`*_windows.go` implementation of the same symbols **re-tags that stub in the same PR** (for example `!linux && !windows`,
`!unix && !windows`), otherwise the two files define the same symbol and the build breaks.

Core v0.2 (W0 to W7) is about **28 working days** (24 if W5 stays deferred, as recommended in 2.3) plus the maintainer's
real-Windows acceptance runs (section 8); W8 adds about 6. These are estimates for planning, not commitments.

## 5. CI plan

- **Every PR:** in the existing Linux job, `GOOS=windows GOARCH=amd64 go build ./...` and `go vet ./...` (cross
  compile; cheap; catches regressions of W0). Same for `arm64`.
- **Windows runner:** a `windows-test` job on `windows-latest` (x64) running `go test ./...` for the Windows-tagged
  packages and the DACL/lock/pipe tests; GitHub-hosted labels `windows-latest`, `windows-2025`, `windows-2022` (x64) and
  `windows-11-arm` (arm64) exist (V, S25).
- **Race tests:** the Go race detector supports `windows/amd64` only (not arm64) and needs a C compiler with mingw-w64
  runtime version 8 or later (V, S26); **whether the `windows-latest` image's compiler meets that is U** (checked in E-W7);
  run `go test -race` on `windows-latest` x64 only and record that arm64 has none.
  `CGO_ENABLED=0` release builds are unaffected.
- **Not in CI:** installing a service, running as `NT SERVICE\cirak`, two-user pipe and socket tests. They are
  maintainer-run acceptance (section 8), because they need an administrator and a second user.
- Skips are never PASS; a Windows job that is skipped or absent is reported as such.

## 6. What stays off on Windows (and the message)

| Feature | Windows v0.2 | `doctor`/start-up text |
|---|---|---|
| Claude Code adapter | off | "off on Windows: no verified isolation equivalent to the ADR-021 wrapper; no SIGINT/SIGTERM semantics" |
| Lifecycle (create, catalog, archive overlay) | off until W8 | "off on Windows until the owner-SID and canonical-path rules are verified" |
| Admin endpoint (`release-guard`) | off until W5 and E-W4 | "off on Windows: the admin endpoint needs a named pipe with an operator group (ADR-028 section 2.3); restart the service to clear an unknown guard" |
| Dashboard unix socket | off until E-W4 | "supported on Linux only; use CIRAK_DASHBOARD_ADDR with a loopback address" (existing text) |
| `doctor --from-unit`, `systemctl` paths | not applicable | "systemd units do not exist on Windows" |
| DPAPI machine scope, `LocalSystem` | never | refused |

## 7. Security invariants carried over (checklist for every slice)

No automatic replay of uncertain mutations; no implicit native permission approval; single writer per session; single-writer
audit; no secret in any output; no listener beyond loopback in local mode; the same ACL, token and bearer semantics. A
Windows primitive that cannot prove one of these is not used.

## 8. Acceptance evidence required before any "supported" claim

E-W1 service installed as `NT SERVICE\cirak` with the printed commands, starts, stops, no recovery action; E-W2 config and
token DACL: every refusal case of 2.1 on a real NTFS volume; E-W3 token storage by file ACL (and, if later chosen,
DPAPI/Credential Manager under the service account); E-W4 two local users: for W5, a `CirakAdmins` member connects to the pipe and a non-member, **an
Administrator included**, is denied; and, if pursued, the AF_UNIX dashboard socket connect is denied for the second user; E-W5 reproducible-build comparison of the windows zip; E-W6 OpenCode
(the pinned version) smoke on native Windows; E-W7 `go test -race` green on `windows-latest`. Until each exists its feature
is **UNVERIFIED** in the docs, as macOS is today (ADR-026 section 1.2).

## 9. Questions for the maintainer (numbered; each with a recommendation, none decided here)

Q6 was split into 6a to 6c and Q13 and Q14 were added after reviews #626 and #628.

1. **Owner and allowed ACEs of config and secret files.** *Recommended:* strict, the owner is the service SID and the only
   allow ACE is the service SID (the analogue of `internal/config/file.go:48-50`, no root exception). *Option:* the relaxed
   form that also accepts `SYSTEM` and `Administrators` as owner and allow ACEs (for backup and administration), a
   deliberate relaxation with no Linux equivalent. Lifecycle roots are separate (2.2) and accept root-equivalent SIDs, as
   Linux accepts root there.
2. **Config locations.** *Recommended:* `%ProgramData%\cirak\config.json` for the system file and
   `%LocalAppData%\cirak\config.json` for the per-user file (`os.UserConfigDir()` is the roaming `%AppData%`, a poor home
   for a secret-adjacent file); the alternative is the Go default.
3. **Service account.** *Recommended:* virtual account `NT SERVICE\cirak`. Alternatives: a dedicated local user (needs a
   password secret) or `LocalService` (shared with other services, weaker).
4. **How the admin server learns who connected (W5 only).** *Recommended:* the reviewed `ImpersonateNamedPipeClient`
   helper of 2.3, failing closed. *Alternative:* the kernel DACL alone with no per-user identity, which leaves only a fixed
   audit principal (`admin:pipe`), weakens the audit trail and also needs the ADR-020 amendment.
5. **Dashboard on Windows.** *Recommended:* TCP loopback form only in v0.2 (parity with Linux's TCP form). Alternative:
   fully off until the AF_UNIX-in-DACL-directory form has E-W4 evidence.
6. **Scope of v0.2, three decisions.**
   - **6a. Claude Code adapter off on Windows.** *Recommended:* yes (no verified isolation equivalent to ADR-021's wrapper).
   - **6b. Lifecycle (create, catalog, archive overlay) off on Windows until W8.** *Recommended:* yes.
   - **6c. `doctor`'s other-account rights evaluator deferred** (prints UNVERIFIED) until W8. *Recommended:* yes; the
     start-time probe does the real check.
7. **Authenticode.** *Recommended:* apply to SignPath Foundation (free for open source, it vouches that the binary was built
   from the repository), and ship the first Windows zip unsigned with the cosign bundle only if the application is not yet
   accepted, labelled as such. Alternative: Microsoft Artifact Signing (price and eligibility U).
8. **Channels for v0.2.** *Recommended:* the zip on the GitHub release (cosign-verified) plus a Scoop bucket first; winget only
   after the Authenticode decision (Q7) and one moderated `winget-pkgs` submission; **no** npm Windows platform packages until
   the launcher's signal behaviour on Windows is verified (Node cannot deliver SIGTERM there; U).
9. **Supported Windows versions and architectures.** Versions: *recommended* Windows 10 22H2 and Windows 11, Windows Server
   2022 and later (AF_UNIX needs 1803 or later). Architectures: *recommended* **amd64 supported**; arm64 is cross-compiled and
   vetted in CI and shipped marked **experimental** until a run on `windows-11-arm` (no race detector on arm64) passes.
10. **Reproducibility.** *Recommended:* it stays a blocker for the word "supported" (ADR-026 section 3.1 is the only independent
    check of the artifact). If the PE cannot be made byte-reproducible (E-W5), the Windows zip ships only as **experimental**
    with the exception written in the release notes and in this ADR, never silently.
11. **WSL 2 in v0.1 (who verifies it).** `docs/QUICKSTART.md` "Windows (WSL2)", merged by #622, already documents the v0.1
    Windows path and marks every WSL-specific step UNVERIFIED (localhost forwarding, the socat/SSH bridge, systemd under
    WSL, DrvFs behaviour). Who runs that verification on a Windows host and where is the evidence kept? *Recommended:* the
    maintainer, or a worker with a Windows host, recording a redacted transcript under `docs/evidence/`; the UNVERIFIED labels
    stay until then.
12. **ADR-026.** On acceptance, amend sections 1.2, 3.1 and 4.3 as stated at the top, and add the Windows rows to the platform
    table with the evidence labels of section 8. *Recommended:* yes.
13. **Operator path to the admin endpoint (new).** How does an operator run `release-guard` on Windows? *Recommended:* off in
    the first release (W5 deferred), then the empty `CirakAdmins` group of 2.3 in the pipe DACL, with **no password secret and
    no Administrators bypass**. Rejected alternatives: an `Administrators` ACE (root-equivalent), `runas` as the virtual
    account (no password; U) and `sc.exe control` user-defined codes (no payload).
14. **Admin principal and the ADR-020 and CONTRACTS amendments (new).** Approve a Windows principal `admin:sid=<SID>` and the
    amendments listed in 2.3 (made in the W5 PR), or keep the admin endpoint off on Windows permanently? *Recommended:*
    approve with W5, Linux text unchanged.

## Sources (all fetched or run on 2026-11-29)

- S1 Local go1.27.2 `go doc os.Root`, `os.Chmod`, `os.Chown`, `os.Process.Signal`, `os.Interrupt`, `syscall.SysProcAttr` (GOOS=windows); GOROOT `src/os/root_windows.go`.
- S2 `golang.org/x/sys@v0.41.0` source: `windows/security_windows.go`, `windows/zsyscall_windows.go`, `windows/types_windows.go`, `windows/syscall_windows.go`, `windows/svc`, `windows/svc/mgr`; `go.mod:8` of this repository.
- S3 https://learn.microsoft.com/en-us/windows/win32/api/aclapi/nf-aclapi-setnamedsecurityinfow
- S4 https://devblogs.microsoft.com/commandline/af_unix-comes-to-windows/
- S5 https://learn.microsoft.com/en-us/windows/win32/winsock/winsock-ioctls
- S6 https://learn.microsoft.com/en-us/windows/win32/api/winbase/nf-winbase-createnamedpipea
- S7 https://learn.microsoft.com/en-us/windows/win32/api/winbase/nf-winbase-getnamedpipeclientprocessid
- S8 https://learn.microsoft.com/en-us/windows/win32/api/namedpipeapi/nf-namedpipeapi-impersonatenamedpipeclient
- S9 https://learn.microsoft.com/en-us/windows/win32/api/fileapi/nf-fileapi-lockfileex
- S10 https://learn.microsoft.com/en-us/windows/win32/services/service-user-accounts
- S11 https://learn.microsoft.com/en-us/windows-server/identity/ad-ds/manage/understand-service-accounts
- S12 https://learn.microsoft.com/en-us/windows/win32/api/dpapi/nf-dpapi-cryptprotectdata
- S13 https://learn.microsoft.com/en-us/windows/win32/api/wincred/nf-wincred-credwritew
- S14 https://opencode.ai/docs/windows-wsl/
- S15 https://code.claude.com/docs/en/setup
- S16 https://learn.microsoft.com/en-us/windows/console/generateconsolectrlevent
- S17 https://goreleaser.com/customization/archive/
- S18 https://signpath.org/
- S19 https://learn.microsoft.com/en-us/azure/trusted-signing/overview (titled "What is Artifact Signing?")
- S20 https://learn.microsoft.com/en-us/windows/security/operating-system-security/virus-and-threat-protection/microsoft-defender-smartscreen/
- S21 https://goreleaser.com/customization/winget/ and https://goreleaser.com/customization/scoop/
- S22 https://learn.microsoft.com/en-us/windows/package-manager/package/repository
- S23 https://docs.npmjs.com/cli/v10/configuring-npm/package-json (`os`, `cpu`)
- S24 https://learn.microsoft.com/en-us/windows/wsl/about
- S25 https://docs.github.com/en/actions/reference/runners/github-hosted-runners
- S26 https://go.dev/doc/articles/race_detector

## Out of scope

Any code change; the Claude Code adapter on Windows (needs its own ADR); a Windows installer (MSI/MSIX); Windows
containers; macOS changes; changing ADR-006/010/020/021/022/023/025 contracts.
