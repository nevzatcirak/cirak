# ADR-032: Install and upgrade hardening from the live findings (ACCEPTED, D54)

Date: 2026-12-03. Status: **ACCEPTED (D54, 2026-12-03)** (merged PROPOSED in #831; the maintainer accepted all five
recommendations of section 13, whose answers are recorded there). Design only: this document changes no code, no
deployment, no unit, no release and no other ADR. Every slice of section 12 takes effect only when it is merged
(the implementation slices are queued behind the earlier rc.6 work). Maintainer direction **2026-12-03** (verbatim): "Sürekli karşılaştığımız hatalara göre
installation yapımızı da iyileştirecek tasklar çıkar." The ten findings below all happened on the live
host (user `cirak`, `v0.1.0-rc.1` → `rc.4`, `cirak.nevzatcirak.com`); the goal is that the next operator
gets through them without the desk. Mandatory reviewers: **C** (B authored) and **A** for items 2, 4, 7
and 10 (security-relevant).

**Revision 3 (2026-12-03, task #899)** answers reviews #882 (C, FAIL: 1 × P2, 5 × P3) and #883 (A,
PASS-WITH-NITS: 5 × P3) of revision 2. The changes: `cirak opencode setup` writes **two** files from one
generated secret — a **raw** `opencode-password` that Cirak's `readSecret` reads and a `server.env`
(`OPENCODE_SERVER_PASSWORD=…`) for the unit's `EnvironmentFile=` — and sets `harness.opencode.username`,
the password-file path and the URL; `cirak upgrade` verifies `checksums.txt` first and compares the
archive hash only against its **verified** entry, pins the workflow path and the `refs/tags/v*` ref,
embeds its trust root, and writes every printed decision to a private audit file; a console identity
**replacement** needs `--yes`; the exactly-one rule is stated at the gate start; the trailing blank line
is removed. Revision 2 (task #875) answered #864/#865 (signed upgrade default, authenticated OpenCode,
item 10, console-install checklist). No maintainer decision (D-item) changes; section 13 keeps the five
questions. This revision merges `main` `a158b3d`.

Base inspected: `main` `a158b3d` (2026-12-03). Evidence marking follows ADR-030: **OBSERVED** = reproduced
on the live host or in the repository (the live findings are the planner's, not re-run by this document);
**DOCUMENTED** = an official page or the installed source, cited; **UNVERIFIED** = neither, and the slice
that must verify it is named.


## 0. Summary of the recommendations

1. **Listener truth.** Report the address the process actually bound over the **admin socket** (it knows
   `net.Listener.Addr()`); `status`/`doctor` use it in remote mode and keep the TCP dial for local mode
   (section 2).
2. **Versioned admin handshake and one upgrade command.** `hello {protocol, version, ops}` first, then
   `cirak upgrade [--version vX]` that downloads and verifies the **signed** release by default (the
   release workflow's pinned identity and issuer; the sigstore bundle is verified over `checksums.txt`
   first and the archive hash is compared with its **verified** entry, with the trust root embedded in the
   binary), checks in-flight through whatever the old process supports, refuses a downgrade without
   `--allow-downgrade`, resolves a symlinked executable, refuses a package-manager-managed path, replaces
   the binary atomically (`O_EXCL` temp + `.old`, the directory chain checked) and restarts and verifies
   the new version (section 3).
3. **Permission preflight with an offered fix.** One shared per-component path check; `doctor --fix` and
   `init --claude` list every caller-owned group/other-writable component and offer `chmod go-w` (y/N);
   `doctor --fix` fchmods an `O_NOFOLLOW` descriptor (no lstat/chmod race), the console gate files join the
   chain, and a single-member private group (UPG) is noted; foreign and system directories are never
   touched (section 4).
4. **OpenCode as a user service, authenticated.** `cirak opencode setup` writes a marked user unit on a
   **non-default free** port with an absolute binary and **two `0600` files from one generated secret** (a
   raw password file for `harness.opencode.password_file`, an env file for the unit's
   `EnvironmentFile=`; `harness.opencode.username` and the URL are written too; `--no-password` is
   explicit with a multi-user warning); `cirak opencode set-key <provider>` writes a `0600` env file with
   a validated provider name and `O_EXCL`; no secret is ever printed, in argv or read back (section 5).
5. **Config edits without JSON by hand.** `cirak config set|add|remove` for the documented list keys and
   the `console.*` non-secret keys (Q4), validated by the same checker the start uses, with a backup and an
   atomic write; removing from the deny paths or adding to roots needs a printed warning and `--yes`
   (section 6).
6. **Reverse proxy snippet; CA stays a runbook step.** `cirak connect --proxy traefik|caddy` prints the
   route/transport snippet; backend CA and certificate generation stay in the root-side runbook (the CA key
   never belongs to the user's home) (section 7).
7. **User and manager preflight.** Refuse a user-unit write when `$USER`/`$XDG_RUNTIME_DIR` disagree with
   the euid; `start`/`status` print the target user and manager before acting; `$LOGNAME` is a note (it
   often differs after `su`) and the macOS line says LaunchAgent (section 8).
8. **Doctor acknowledgement, not a permanent warning.** `doctor.acknowledge: ["shared_account"]` turns the
   dedicated-account warning into an `acknowledged:` line and lets a clean host exit 0; it never suppresses
   a refusal (section 9).
9. **Release hygiene.** Pin `SOURCE_DATE_EPOCH`/archive mtimes and add a two-build archive-bytes gate;
   document that a draft is invisible to `releases/latest`, so a "missing release" is never a reason to
   re-run the tag (section 10).
10. **Console identities and setup (item 10).** `console.allowed_identities` accepts a native JSON array of
    `{user,email}` in the config file (the string form stays for the env var; exactly one identity at the
    gate start), and `cirak console setup`/`config set console.*` writes it; **any change of the identity
    pair** (with one identity a replacement changes who can open the console) takes `--yes`, as does
    adding a host; the console-install checklist (#117) goes to `CONSOLE.md` and `doctor` (section 11).

Six slices carry all ten items (section 12); the five maintainer questions with recommendations are
section 13.


## 1. Evidence base

| # | Live finding (planner-provided, OBSERVED) | Code today |
| --- | --- | --- |
| 1 | Behind `hb-firewall --instance cirak`, only Traefik may reach `172.18.0.1:8444`; `status`/`doctor` dial from the host and print `listening: no` while the Bridge logs `Bridge listening`. | `cmd/cirak/service_apply.go:142-160` (dial of `probeAddress`); `cmd/cirak/unitsvc.go:430-456` (doctor probe); `cmd/cirak/main.go:239-256` (bind inside `ListenAndServe`). |
| 2 | rc.3's admin socket answers `status` with `INVALID_INPUT`, so rc.4's `restart` refuses without `--force`; rc.2 had no socket. | `internal/admin/admin.go` `readRequest` (`DisallowUnknownFields`, `:332`), `Handle` (status and unknown op, `:371-382`), `cmd/cirak/service.go:544-566` (guard). |
| 3 | `~/.local`, `~/.local/state`, `~/.local/share` were 0775 (umask-002 installers) → three failed starts. | `cmd/cirak/configcheck.go:581-600` (leaf only), `internal/execution/ownership_linux.go:22-43`, `internal/overlay/overlay.go:207-230`, `cmd/cirak/initfs.go:52-73`. |
| 4 | Hand-written `opencode.service` + drop-in + env file; the key landed outside the deny list once; a `nohup` server died on shell exit. | `cmd/cirak/unit.go` (marked units, `cirak` only); `cmd/cirak/opencodeunit.go` (read-only scan); `cmd/cirak/claudesingle.go:407` (default deny paths). |
| 5 | The model allowlist was edited with a Python one-liner. | `internal/config/schema.go:60-120` (closed keys), `internal/config/parse.go:84`, `internal/config/file.go:18-70`; no write path. |
| 6 | Backend CA/cert and the Traefik snippet were manual; once the CA key landed in the user's home. | `cmd/cirak/connect.go:129-430`, `cmd/cirak/connect_cert.go:1-110` (loopback origin cert for the tunnel), `docs/deploy/TRAEFIK_PRIVATE_BACKEND.md`. |
| 7 | Pasted blocks ran as the wrong user after `machinectl shell`; a root user unit was created and crash-looped. | `cmd/cirak/service.go:196-245` (`kind`), `:316-390` (no target line before acting). |
| 8 | The permanent "dedicated account recommended" warning keeps `doctor` at exit 1. | `cmd/cirak/claudesingle.go:437-464` (`claudeAccountWarning`), `cmd/cirak/claudeinit.go:317-321` (warn), `cmd/cirak/configcheck.go:46-70` (counters). |
| 9 | Archives differ between attempts of the same commit; a draft release was not where the runbook said to look. | `.goreleaser.yaml:29` (`mod_timestamp` already set), `:109`/`:120` (SBOM/sign), `scripts/release/reproduce.sh` (binary only), `check-archives.sh` (binaries/checksums only), `.github/workflows/release.yml:131-171`. |
| 10 | `console.allowed_identities` in the config file demands a JSON **string** while `console.hosts`/`console.code_hosts` accept native arrays; the console-install findings (`${VAR:?}` not interpolated by `docker stack deploy`, `--trusted-proxy-ip`, `read:org`, `--whitelist-domain`, primary email, code-server `config.yaml` 0664, the console gate files not in the preflight/doctor). | `internal/config/parse.go:216`, `internal/config/console.go:63` (string only); `docs/deploy/CONSOLE.md`; `internal/console/secretfile_unix.go`; `cmd/cirak/configcheck.go`/`doctor.go` (no console path). |

The product already has the right fences for most of these (a private admin socket peer-checked by uid, a
closed config schema, marked service files, a read-only doctor). The recommendations extend those fences;
none weakens one. The two additional **review** findings (the checksum-only upgrade default and the
unauthenticated OpenCode server, #864/#865) are corrections to this ADR's text, not new live findings, and
are not re-run here.

## 2. Item 1 — the listener the process actually bound

### Options

| Option | What it is | Verdict |
| --- | --- | --- |
| (a) | Keep the TCP dial and add a firewall exception for the host. | **Rejected.** It opens the backend to the host and still only proves a dial from one place; the report stays false in any other filtered path. |
| (b) | Parse `Bridge listening on …` from the journal. | **Rejected.** Journal access needs privileges, the line is free text, and a restarted process can interleave. |
| (c) | The process reports the bound listener over the **admin socket**; the TCP dial stays for local mode and as a second, labelled check. | **Recommended.** The process knows the final address (a wildcard bind, port `0`, a failed/partial bind); the socket is already private, uid-checked and read-only for `status`. |

### Recommendation

- Bind explicitly (`net.Listen`, then `srv.Serve` or `srv.ServeTLS`/`tls.NewListener`) so the address is
  known before serving; log it once: `Bridge listening on <configured> (bound <actual>, tls=…)`.
- Extend the admin `status` response with a read-only `listen` object: `bound`, `tls`, `started_at`, plus
  `protocol`/`version`/`ops` from section 3. Before the bind it is `unknown`; a failed bind never serves.
- `status` prints `listening: yes (bound <addr>, TLS, reported by the process)` when the admin socket
  answers; in local mode it keeps the dial (a dial also proves acceptance) and may print both. In remote
  mode a dial failure no longer means “not listening”: it prints
  `listening: unknown from the host (the process reports bound <addr>; the host dial is filtered)`.
  `doctor` does the same and keeps the `/proc/<pid>` check as corroboration, not as the verdict.
- Never report a certificate path, a key path or a token; the bound address is not a secret.

### Security notes

The admin socket is `0700` in a `0700` directory, one newline-delimited request, peer uid checked
(`internal/admin`); `status` writes no audit line and changes nothing. A read-only ingress opens no admin
socket: in that mode the report stays the dial with the “read-only process, dial only” wording. The
listener address is the process's own; it cannot be steered by a request.


## 3. Item 2 — versioned admin handshake and `cirak upgrade`

### Options

| Option | What it is | Verdict |
| --- | --- | --- |
| (a) | Keep `--force` as the upgrade path. | **Rejected.** It teaches the operator to override the guard on every upgrade; unknown must stay unknown. |
| (b) | New fields on the existing `status` request. | **Rejected.** Old servers refuse unknown fields (`DisallowUnknownFields` in `readRequest`, `internal/admin/admin.go:332`), so a newer client would break the very check it needs. |
| (c) | A minimal `hello` op first, then only the ops the server advertises; a client-side degrade to legacy `status` and then to “unknown”. `cirak upgrade` in the binary, **signed by default**. | **Recommended.** The request that must work on old servers (`{"op":"hello"}` and `{"op":"status"}`) carries no new field; the upgrade is one authenticated command with a clear fallback. |

### Recommendation — protocol

`hello` request: `{"op":"hello"}` only. Response:
`{"outcome":"ok","protocol":1,"version":"v0.4.0","ops":["hello","status","release_guard"]}`.
Rules:

1. A new client sends `hello`; on `INVALID_INPUT unsupported operation` (or a malformed/empty socket) it
   records **protocol 0** and tries the legacy `status`; `INVALID_INPUT` there means “status op absent”.
2. A new feature is used only when `hello.ops` lists it. Adding fields to an *old* request is forbidden; a
   new op is additive.
3. `status` gains `listen` (section 2) and `protocol`/`version`; old clients ignore extra JSON fields
   (`admin.Call` uses `json.Unmarshal` without `DisallowUnknownFields`), so this is backward compatible.
4. The in-flight answer stays tri-state: `n`, `0`, or **unknown**; the restart guard refuses on unknown and
   names `--force`, exactly as `cmd/cirak/service.go:544-566` does now.
5. A `hello` to an rc.2–rc.4 server reaches the same `s.refuse(...)` path as an unsupported op
   (`Handle`, `internal/admin/admin.go:381-382`), so that one probe would write a refused guard-release audit line;
   S2 either accepts that single line and documents it or adds a quiet, non-auditing `hello` op. Cross-
   reference **R4-INFLIGHT** (#835/#836): an unresolved Claude run still counts in flight and `cirak
   upgrade` meets the same guard; the operator release (`cirak admin release-guard`) is the remedy.

### Recommendation — `cirak upgrade`

`cirak upgrade [--version vX] [--allow-downgrade] [--check] [--dry-run] [--force] [--yes] [--insecure-checksum-only]`

1. **Target and the monotonic rule.** `--version` (validated `v[0-9]…`, no shell metacharacters) or the
   `releases/latest` redirect. The `latest` redirect **skips prereleases and drafts**, so on a host running
   a prerelease (`rc.4`) a bare upgrade would find no newer stable or would **downgrade**; a target older
   than the running version is refused unless `--allow-downgrade` is typed, and a prerelease is chosen with
   `--version`. The refusal/choice is printed and audited. Only `https://github.com/nevzatcirak/cirak/releases`.
2. **Verify — the signature is the default, and it binds the archive through `checksums.txt`.** Fetch the
   archive, `checksums.txt` and the sigstore bundle for the tag. Verify the bundle over **`checksums.txt`**
   first, **in-process** (the sigstore/cosign library, with its trust root embedded in the binary: the
   Fulcio/Rekor TUF material is compiled in and refreshed only by a new signed release, so an upgrade
   fetches nothing beyond the fixed release URL) or with an **absolute, packaged** verifier that carries
   its own roots (never a PATH search). The certificate identity is pinned to the release workflow's
   **path** and the **`refs/tags/v*` ref**, not the repository alone. **Then** compare the archive's
   sha256 with the matching entry of that **verified** `checksums.txt`; never hash the archive against an
   unverified checksums file, and do **not** execute the new file (`cirak version`) or start it before both
   checks pass. The unauthenticated path exists only as `--insecure-checksum-only`, which must be typed, is
   printed and audited, and is **refused under `--yes`** (non-interactive); the default can never silently
   degrade the way `install.sh`’s “cosign-when-present” does. A parity test keeps the rules aligned with
   `install.sh` where they overlap; the embedded-trust-root choice and its dependency are called out in
   section 14.
3. **Extract safely.** Only the `cirak` member; refuse `..`, absolute paths, symlinks and hardlinks; the
   byte bound is on the `cirak` member itself (not only a name check).
4. **In-flight.** `hello` → `status` → unknown. Unknown requires `--force` or an interactive `[y/N]`
   (default **No**; the answer is printed and audited); it is never treated as 0. R4-INFLIGHT.
5. **Stop and replace.** Resolve `os.Executable()` through `EvalSymlinks` and replace the **target**,
   keeping the symlink; the temp and `<exe>.old` are created `O_EXCL` in the same directory; that directory
   must pass the section 4 chain check (not group/other-writable, not a symlink) before any write; preserve
   `0755`. If the resolved binary is managed by a package manager (a Homebrew prefix, a `.deb`/`.rpm` path),
   do not overwrite it: print the manager’s command (`brew upgrade`, `dnf`, `apt`) and exit. A non-writable
   `/usr/bin/cirak` prints the system-install command, never `sudo`.
6. **Start and verify.** Start, poll `hello`/`status` until the new `version` answers (bounded, e.g. 30 s);
   on failure restore `<exe>.old`, start it and print what happened. `--check` prints current/latest only;
   `--dry-run` stops before download.
7. **Fallback text.** Every failure ends with the manual path: `install.sh --version vX` + `cirak restart`
   (or the package command), never with “unknown, try again”.
8. **Where “printed and audited” goes.** `cirak upgrade` is a client: the Bridge's audit ring belongs to a
   different process and is unavailable to it. Every decision the steps above print
   (`--insecure-checksum-only`, the downgrade refusal or `--allow-downgrade` acceptance, the `[y/N]`
   answer, `--force`, the rollback) goes to **stderr** and is appended as one line to
   `<state dir>/cirak/upgrade-audit.log` (`$XDG_STATE_HOME/cirak` or `~/.local/state/cirak`; directory
   `0700`, file `0600`, `O_APPEND|O_NOFOLLOW`, one line per decision with the tag and the decision, never
   a token or a value). A failure to open the audit file refuses the upgrade before the replacement
   starts; `--dry-run` writes neither.

### Security notes

The tool never prints or logs a token; the release URL is fixed to the repository and `https`; the sigstore
bundle over `checksums.txt` is verified against the pinned workflow path and `refs/tags/v*` ref before the
archive is hashed or extracted, with the trust root embedded in the binary; the checksum-only path is
explicit, printed, audited and unavailable under `--yes`; the new file is not executed before that check.
The audit file lives in the caller's `0700` state directory, is `0600` and never holds a token. `--force`
is explicit and printed. The upgrade replaces only the caller's own binary; a package-manager or system
path is a printed instruction, not an escalation. Rollback keeps the previous binary in the same directory,
mode `0755`, not world-writable.

## 4. Item 3 — permission preflight with an offered fix

The live 0775 directories matter because the leaf being `0700` does not help when a **group** member can
rename the leaf's ancestors: the attacker owns a sibling path in a writable component. The current checks
look at the leaf (`privateDir` mode `0700`, `openLockDir` `st.Uid`/`0077`, `overlay.dir` `0700`) but not at
every component from the home down.

### Options

| Option | What it is | Verdict |
| --- | --- | --- |
| (a) | Keep failing with `must have mode 0700`; document `chmod` in the runbook. | **Rejected.** That is the live experience: three starts, three opaque failures, no single list. |
| (b) | Let `start` chmod silently. | **Rejected.** A start must not mutate modes; a wrong chmod on a shared directory is a silent policy change. |
| (c) | One shared per-component check; `doctor --fix` and `init --claude` **offer** `chmod go-w` (y/N, `--yes`), `start` refuses with the same list and the command, never fixes. | **Recommended.** The operator sees every offending component once, fixes only what they own, and the start stays non-mutating. |

### Recommendation

- New shared helper `security.CheckPrivateChain(path, uid)` (name for the slice) that returns, for every
  component from the root to the leaf: `group/other-writable` (mode `&0o022`), `not-a-directory`,
  `symlink`, `not-owned-by-uid` (reported, not offered), and for the leaf also `mode != 0700` when the
  caller requires privacy. Sticky root-owned components (`/tmp`) are skipped (sticky prevents rename) and
  never offered. The same helper backs `configcheck.privateDir`, `execution.openLockDir`,
  `overlay.openDir`, `initfs.checkTargetDir`, `internal/console/secretfile_unix.go` and the doctor's
  lifecycle checks, so the rules cannot drift.
- `doctor --fix [--yes] [--dry-run]`: for each **caller-owned** offending component, prompt
  `chmod go-w <path>? [y/N]` (default No), apply only `chmod o-w,g-w` (keep owner `rwx`, keep the rest),
  re-stat, print the change; with `--yes` apply all; with `--dry-run` print the list and change nothing.
  Foreign or root-owned components are printed with “not yours; ask its owner” and never modified.
  Symlinks are refused, not followed. It opens each component with `O_NOFOLLOW|O_DIRECTORY` and
  `fchmod`s the descriptor, not `lstat`-then-`chmod`: a group member who can rename a component in a
  group-writable directory is the item 3 attacker and could swap in a symlink between the check and the
  chmod (only removed bits, so the impact is low, but the race is closed). A single-member private group
  (UPG) makes `0775` harmless in practice, but the rule is group/other write and the preflight still
  flags it with a note.
- The console gate's own paths join the chain: `console.gate_secret_file`, the TLS key (and cert)
  ancestors and the console socket directory; `configcheck.go`/`doctor.go` gain a console path check
  (the live `~/.config` 0775 gate refusal was not caught), and `internal/console/secretfile_unix.go` uses
  the same helper.
- `init --claude` runs the same list at the first failure and offers the same per-component fix; it never
  continues silently.
- `start` refuses with the component list and the exact `doctor --fix` command (one line), so the next
  operator is not left with “mode 0700”.
- Exit codes: `doctor`'s exit reflects remaining findings (a fixed host exits 0); a declined fix keeps the
  warning/refusal.

### Security notes

Only `go-w` (remove group/other write) is ever applied; never `0700` on a component the user may share
(e.g. `~/.local`), never a foreign owner, never a symlink. The check reads metadata only and prints paths;
it never reads a file. A component that cannot be `lstat`ed is a refusal, not a skip.


## 5. Item 4 — OpenCode as a user service and the provider key

### Options

| Option | What it is | Verdict |
| --- | --- | --- |
| (a) | Keep the hand-written unit and the `nohup` server. | **Rejected.** That is the live finding: a lost server, a hand-made drop-in, the key outside the deny list. |
| (b) | A system unit (root). | **Rejected for the default.** It needs root, runs OpenCode as a service user, and moves the key out of the caller's own deny list; the live setup is a user service. |
| (c) | `cirak opencode setup` + `set-key`: a marked, **authenticated** user unit, a marked drop-in, two `0600` files from one secret (a raw password file and an env file) inside the default deny path, restart. | **Recommended.** Minimal privilege, no secret in the unit/journal/argv, and the existing unit reader (`opencodeunit.go`) sees the source it should protect. |

### Recommendation

- `cirak opencode setup [--port N] [--unit NAME] [--password-file PATH] [--no-password]`: write
  `$XDG_CONFIG_HOME/systemd/user/opencode.service` (default; `--unit` validated like
  `systemUnitUserPattern`) with the marker `Written by "cirak opencode setup"`; `ExecStart` is the
  **absolute, clean, regular** `opencode` binary (owned by the caller or root, not group/other-writable, in
  directories likewise — the A1 command rule), resolved once and never a PATH lookup; `WorkingDirectory` the
  first admitted root; `Restart=on-failure`; `WantedBy=default.target`. **Authentication is on by default,
  in two files from one secret.** Generate one random password and write, inside the default deny paths,
  both `~/.config/opencode/opencode-password` (**raw**: the password plus one trailing newline — the format
  `cmd/cirak/secret.go` `readSecret` reads) and `~/.config/opencode/server.env`
  (**`OPENCODE_SERVER_PASSWORD=<the same value>`** — the format systemd's `EnvironmentFile=` reads), each
  `0600` and created `O_EXCL`; the value is never printed, logged or put in argv. Add the marked drop-in
  `EnvironmentFile=%h/.config/opencode/server.env`, and in **one atomic config write** set
  `harness.opencode.password_file` to the **raw** file, `harness.opencode.username` to the basic-auth user
  the server expects (default `opencode`, the QUICKSTART value) and `harness.opencode.url` to the chosen
  non-default port (the old text only printed the URL key, which left Cirak on 4096). `--password-file PATH`
  uses an existing absolute, private, caller-owned **raw** file for Cirak instead, allowed only under
  the effective deny paths, and renders `server.env` from it without printing the value; it never modifies
  the given file. If either generated file or a target config key exists without this command's mark,
  refuse and change nothing; a partially written pair is removed before exit. Refuse to write a unit
  without a password unless `--no-password` is typed; that flag prints a multi-user warning (any local
  user/process can drive the server with the caller's provider key and file access), writes neither
  password file nor the two password/username config keys, and leaves the unit without an
  `EnvironmentFile=`. The **port** defaults to a **free non-default** port (scan from 4196; never 4096;
  `--port N` validated 1024–65535 and refused if bound; a listener check). An existing unmarked unit is
  never overwritten: print its path and stop. Verify the installed `opencode serve --help` accepts the flags
  (UNVERIFIED for 1.19.4; the slice refuses with the detected usage if not). Print the `loginctl
  enable-linger "$USER"` hint (a system-level action Cirak never runs). After the restart, **probe** the
  server: an unauthenticated request is refused and a request with the generated username/password
  succeeds; `setup` does not report success until both hold.
- `cirak opencode set-key <provider>`: validate `<provider>` as a closed name
  (`^[a-z][a-z0-9-]{0,31}$`, so `../x` cannot escape the file name), map it to a closed env name or an
  explicit `--env-name` (`^[A-Z][A-Z0-9_]{1,63}$`), read the value **without echo** (no argv; `--stdin` is
  explicit and prints a shell-history/pipe warning), refuse a newline/NUL/control character, create
  `~/.config/opencode/<provider>.env` with `O_CREATE|O_EXCL` and mode `0600` **before** writing (not chmod
  afterwards), one `NAME=value` line; if it exists, refuse unless `--force`, and never read it (no backup of
  an old key). Write or refresh the marked drop-in with `EnvironmentFile=%h/.config/opencode/<provider>.env`,
  `daemon-reload`, restart `opencode.service`, verify active, and when the unit's port is non-default
  write `harness.opencode.url` in the same atomic config write (print the key, never a value).
  **Residual:** an `EnvironmentFile=` key lands in the OpenCode process
  environment, visible to its own shell tools and `/proc/<pid>/environ` to the same-user agent; the deny
  list protects the Claude side only. A later drop-in with an empty `EnvironmentFile=` would silently drop
  the key from the unit **and** Cirak's own unit scan (the per-unit reset rule of R3-LIVE); `doctor`
  compares the key file against the effective unit once `systemctl --user show` is available (UNVERIFIED).
- Both commands print what they did (paths, unit, port), never a value; both refuse when the unit is not
  one Cirak wrote. The default deny path already covers `~/.config/opencode`
  (`cmd/cirak/claudesingle.go:407`); add a doctor check that the password/key files are `0600`, owned by the
  caller, and (in single_user) under an effective deny path, and that the unit's effective `EnvironmentFile=`
  still names them.

### Security notes

The password and the provider key never appear in the unit, the journal, the process argv, the config JSON
or an error message; the two password files are `0600`, derived from one generated value that is never
printed, and live in a directory the read tools cannot open; the drop-in is marked and replaceable only by
the same command; a foreign `opencode.service` or env file is left alone. The raw file is the only one
Cirak reads and the `NAME=value` file is the only one systemd reads, so the two formats never share a
path; the authenticated probe catches a miswiring (the env file read as a password returns the whole
`NAME=value` line, and a raw file in `EnvironmentFile=` leaves the server open) before success is
reported. `set-key` never reads an existing key (only `Lstat`s the path). The service binds loopback only
and requires the generated password by default; `--no-password` is a printed multi-user warning, not a
silent default. The provider-key residual (`/proc/<pid>/environ`, the agent's own shell) is stated, not
hidden.

## 6. Item 5 — configuration edits without hand-editing JSON

### Options

| Option | What it is | Verdict |
| --- | --- | --- |
| (a) | `jq`/Python one-liners. | **Rejected.** The live finding; no validation, no file rules, easy to write `0644`. |
| (b) | A full interactive JSON editor. | **Rejected for now.** Big surface, and it invites secret keys. |
| (c) | `cirak config set|add|remove` over the existing closed schema, with the runtime checker before the write. | **Recommended.** Small, testable, and the checker already exists. |

### Recommendation

`cirak config set|add|remove <key> <value> [--config path] [--dry-run]`

- **Allowlist (first slice):** `harness.opencode.models`, `harness.opencode.agents`, `acl.roots`,
  `harness.claude.deny_paths`, `harness.claude.models` — exactly the keys the finding names — plus the
  **`console.*` non-secret keys** of item 10 (`console.allowed_identities` in its native array/string
  form, `console.hosts`, `console.code_hosts`, `console.code_url`), folded into Q4. `set` replaces a list
  (split by the key's `ListForm`), `add`/`remove` one element (dedup, order kept); removing the last
  element writes the explicit unset `[]`, which the start then judges. A secret-bearing key (token, TLS
  key, gate secret, password files) and any key outside the allowlist is refused with a one-line reason.
  `cirak console setup` is the friendlier path for the identity pair (item 10.1); it writes the config
  `0600` and never the gate secret or TLS key.
- **Weakening edits** (`remove harness.claude.deny_paths`, `add acl.roots`) need a printed warning and
  `--yes`: the caller is the same user, so no new authority, but a one-line command must not silently
  widen what the read tools reach or which roots are admitted. **Any change of
  `console.allowed_identities`** takes the same warning and `--yes`: with exactly one identity a
  replacement does not widen the set but changes who can open the console entirely, so it is never a
  no-confirmation edit. Adding a console host is a widening and needs `--yes`; removing a host needs none.
- **Read** through the strict loader (owner, `0600`, parent not `022`, no symlink); **modify** the typed
  value; **validate** the candidate with the same effective-config checker the start uses (the `config
  check` path, no listener, no write) and refuse on any refusal (warnings are printed; `--dry-run` prints
  the intended edit and the warnings).
- **Write** only after validation: `config.json.bak-<stamp>` (`0600`, exclusive) + a temp file + `rename`
  in the same directory, final mode `0600`, parent rules re-checked. The backup helper is the one `init`
  uses (`cmd/cirak/initfs.go:75-110`), moved next to the config writer so both share it.
- The command prints the key and the new count/values (never a secret; the allowlist has none) and the
  backup path. Unknown subcommands and extra arguments refuse.

### Security notes

No free-form JSON, no secret key, no `eval`; the write path is the existing `0600`/owner/no-symlink rule;
a refused validation leaves the file byte-identical; the backup holds the old paths/model list, not a
secret. `--dry-run` writes nothing.

## 7. Item 6 — reverse proxy snippet; backend CA remains a runbook step

### Options

| Option | What it is | Verdict |
| --- | --- | --- |
| (a) | A new root command `cirak tls backend --user <name>` in this slice. | **Not recommended now.** It adds a privileged surface (CA private key) to the product for one operational step, and packaging/rotation/revocation are not designed. |
| (b) | Generate the CA in the user's home. | **Rejected.** This is the live incident: a CA key must not be user-owned. |
| (c) | `cirak connect --proxy traefik|caddy` prints a golden snippet; the CA/cert generation stays a root-side runbook step (documented, with `cirak doctor` verifying the leaf). | **Recommended.** The useful, error-prone part is the snippet; the privileged part stays with the operator who already owns the proxy. |

### Recommendation

- `cirak connect --proxy traefik|caddy [--config path] [--ca-file PATH]`: requires remote TLS, a
  `server.listen` and `server.public_origin`; prints (never writes) a golden snippet: Traefik `ServersTransport`
  with `rootCAs=<ca-file>`, `serverName=<origin host>`, plus the router/service on `<origin host>` to
  `<backend host>:<port>`; Caddy `reverse_proxy https://<backend> { transport http { tls_trusted_ca_certs
  <ca> } }`. No secret, no token, no key; the CA path is the operator's file; the command does not contact
  the proxy or the backend.
- The snippet states the precondition (the backend on a private interface, a firewall rule from the proxy
  only) and that a private bind alone is not isolation (already in
  `docs/deploy/TRAEFIK_PRIVATE_BACKEND.md`).
- `cirak doctor` gains one read-only check: the configured TLS certificate SAN matches the public origin,
  the key is private, and the chain verifies against the given CA; it never reads the CA private key.
- The runbook keeps: root creates the CA (key root-only `0600`), issues the backend cert/key, hands the
  server key to the user `0600`; the user runs `cirak connect --proxy`. A future ADR may add a root
  `cirak tls backend`; it is not in these six slices.

### Security notes

The CA key never leaves root ownership; the snippet contains no secret; the command validates the origin
with the same rules as the start; no proxy config is written or reloaded; no network contact.

## 8. Item 7 — user and manager identity preflight

### Options

| Option | What it is | Verdict |
| --- | --- | --- |
| (a) | Nothing; the operator sees the crash loop. | **Rejected.** The live finding: a root user unit created from the wrong environment. |
| (b) | Sanitize `$USER`/`$XDG_RUNTIME_DIR` silently and proceed. | **Rejected.** It hides a real misconfiguration and may write into the wrong manager. |
| (c) | Refuse a user-unit write when the effective identity and the environment disagree; print the target user and manager before acting. | **Recommended.** Cheap, fail closed, and tells the operator what to run. |

### Recommendation

- New `callerIdentity(euid, lookupUser, env)`:
  - `$USER` (when set) must equal the euid's account name; a mismatch is a refusal for any write into a
    **user** manager (`start`, `opencode setup`, user-unit drop-ins): “you are uid N (<name>) but
    $USER=<x>; run as <name> or use the system command”. `$LOGNAME` is printed only as a note: it often
    differs legitimately after `su`, so it does not refuse on its own.
  - `$XDG_RUNTIME_DIR` (when set) must be owned by the euid, mode `0700`, and end in `/<uid>` (e.g.
    `/run/user/1000`); otherwise the user manager is not the caller's: refuse writing a user unit (systemd
    itself would reject or use a foreign runtime).
  - `$HOME` must be the euid's home (the account database): a mismatch is a refusal for `init --claude`,
    `opencode set-key` and config writes.
- `start` and `status` print one line first: `target: user <name> (uid N); systemd --user (unit
  cirak.service)`; root: `target: root (uid 0); system manager (unit cirak-root.service)`; no manager:
  `target: user <name> (uid N); foreground`. On macOS the line says the LaunchAgent
  (`~/Library/LaunchAgents/dev.cirak.agent.plist`) and there is no `XDG_RUNTIME_DIR`. The line is printed
  before `enable --now` and before any write; `--quiet` is not added (the line is the fix for the finding).
- The existing `running as root: … prefer a normal user` warning stays (it is different information).

### Security notes

The check reads the account database and stats the runtime directory; it prints names and paths, never a
token; it refuses, never escalates or rewrites a unit. A consistent root environment still works through
root's own system unit; `sudo -u <user>` and `machinectl shell <user>` pass; a root shell that still
carries another user's `$USER`/`$XDG_RUNTIME_DIR` (the live `machinectl shell` case) is refused for
user-unit writes.

## 9. Item 8 — doctor acknowledgement

### Options

| Option | What it is | Verdict |
| --- | --- | --- |
| (a) | Leave the permanent warning. | **Rejected.** A clean shared-account host never exits 0, so doctor becomes noise and operators stop reading it. |
| (b) | A CLI flag only (`doctor --ack`). | **Not preferred.** It is per-invocation and invisible in the config the start uses. |
| (c) | A config key `doctor.acknowledge` with a closed token list, printed when it applies; it never suppresses a refusal. | **Recommended.** Persistent, reviewable, and the host can be clean without hiding the fact. |

### Recommendation

- New schema key `doctor.acknowledge` (List, Comma, Env `CIRAK_DOCTOR_ACKNOWLEDGE`, Guarded), closed values
  in the first slice: `shared_account`. `doctor` prints
  `acknowledged: shared_account (this account holds <paths>; the Claude read tools could reach them)` and
  does **not** increment `warnings` for that line; every other warning and every refusal still counts.
- `doctor --no-ack` prints the raw warning and the acknowledgement state (for a fresh look); no other
  behaviour changes. `init --claude` prints the acknowledgement when it is configured, and still prints
  what is held.
- The value is validated like the other enums; an unknown token is a refusal, not a silent ignore.

### Security notes

The acknowledgement is not a security control: the deny paths and the single-user refusals do not change.
It documents the operator's decision in the same file as the rest of the policy and prints the held paths
so the decision stays visible.

## 10. Item 9 — release reproducibility and draft visibility

### Options

| Option | What it is | Verdict |
| --- | --- | --- |
| (a) | Keep `mod_timestamp` and trust the binary-only `reproduce` job. | **Rejected.** Archives still differ between attempts (file mtimes/tar/gzip metadata), so a maintainer cannot compare two attempts. |
| (b) | Sign/SBOM-inside reproducibility. | **Rejected.** Signatures and SBOM timestamps/IDs are non-deterministic by design; they must be excluded from the claim. |
| (c) | Pin `SOURCE_DATE_EPOCH` and archive file mtimes; add a two-build archive-bytes gate; document the draft lag. | **Recommended.** The claim becomes “the archives and checksums are reproducible; signatures/SBOM are additional and expected to differ”. |

### Recommendation

- In `release.yml` (build job), export `SOURCE_DATE_EPOCH=$(git log -1 --format=%ct)` and pass the same
  value to every archive entry: set `archives[].files[].info.mtime: "{{ .CommitTimestamp }}"` for LICENSE,
  README and the binary (GoReleaser `file_info`; the exact key is **UNVERIFIED** until slice S6 step 0
  builds twice and compares — if the native option does not pin tar/gzip metadata, post-process with
  `tar --mtime=@$SOURCE_DATE_EPOCH --owner=0 --group=0 --numeric-owner` + `gzip -n`, and say so in the
  workflow comment).
- Add a `reproducibility` job (or extend `reproduce`) that builds the archives twice from the same commit
  in separate directories/runs with the same `SOURCE_DATE_EPOCH`, compares `sha256` of the two
  `cirak_<os>_<arch>.tar.gz` sets and of `checksums.txt` **before** signing/SBOM, and fails on any
  difference. Keep the existing per-binary `reproduce.sh`/`check-archives.sh` gates unchanged.
- Document in `docs/deploy/CHANNELS_RUNBOOK.md` (and the release section of the H5 runbook): a draft is not
  visible to `releases/latest` or an unauthenticated `gh release view`; locate it with
  `gh release list --include-drafts` or the URL in the GoReleaser log, and never re-run the tag because
  “the release is missing”. `release.yml` stays a draft-only pipeline; no `workflow_dispatch`.
- Keep the signature/SBOM note: `checksums.txt.sigstore.json` and the SPDX documents are expected to
  differ between builds; the reproducible unit is the archives + `checksums.txt` without the bundle.

### Security notes

`SOURCE_DATE_EPOCH` is derived from the commit (no clock input); the gate compares bytes, not
self-reported times; the signing identity and the tag-prefix rule are unchanged; a draft is still
published by hand only.


## 11. Item 10 — console identities and the console-install checklist

### 10.1 `console.allowed_identities`: native array in the file, string in the env

Today the config file demands a JSON **string** for `console.allowed_identities`
(`internal/config/parse.go:216`, `console.go:63`; the error says “must be a JSON array of `{user,email}`
objects”), while `console.hosts`/`console.code_hosts` accept native arrays. The desk addendum (#829,
2026-12-03 08:42Z) asks for the native form and a setup command.

- **Format.** The config **file** accepts a native JSON **array of `{user,email}` objects**; the **env var
  stays the string form** (a JSON array text), because the environment has no types. One parser handles
  both; both fields are required (non-empty; the case/whitespace rules of ADR-031); the gate keeps its
  **exactly-one identity** rule. The parser validates the shape only (as today: it accepts any count); an
  array with two entries is refused by the **gate start** and by `cirak config check` — the same
  effective-config check the start runs — not by the config load. A native array in the env var is still
  refused (it is the string form there).
- **`cirak console setup`** (or `cirak config set console.*` with a printed confirmation) writes the
  identity pair, the hosts and the file paths (the gate secret and TLS key paths, not their contents) with
  the same strict loader/backup/atomic `0600` write as item 5; it never writes the gate secret or the TLS
  key. **Any change of the identity pair** is printed and needs `--yes`: with exactly one identity a
  replacement changes who can open the console entirely, so it is neither a widening (a new entry) nor a
  narrowing (a removal) and never a no-confirmation edit. Adding a console host is a widening and needs
  `--yes`; removing a host needs no extra confirmation. The `console.*` non-secret keys join the
  `config set` allowlist in Q4; the gate secret/TLS keys stay manual.
- **Tests/mutants.** String form accepted (env and file); native array accepted (file); two entries
  refused by the **gate start** (the parser accepts the shape) and by `config check`; empty user/email
  refused; a native array in the env refused; `console setup` writes `0600` and no secret; an identity
  replacement and a host addition need `--yes`; mutants “the gate accepts two entries”, “empty user
  accepted”, “setup writes the secret”, “identity replacement without `--yes`”. Fold into Q4; **S5**
  carries the slice — its two-entries test names the gate start, not the loader.
- **Why the gate rule stays.** The identity is the only forward-auth subject Cirak trusts; a second entry
  would make “exactly one operator” ambiguous and widen console access silently. The config accepts the
  array for operator convenience, but the **one** entry is the contract.

### 10.2 The console-install checklist (#117)

These are deployment-side findings; the runbook `docs/deploy/CONSOLE.md` and a `doctor` line are their
home, and S6 updates both:

- **Stack file interpolation.** `docker stack deploy` does not expand `${VAR:?msg}`; the runbook pins the
  image by **digest** and refuses a stack file that relies on `${...}`; the compose/deploy check reads the
  file, never the environment.
- **`--trusted-proxy-ip`** (already in `docs/deploy/CONSOLE.md`): keep it, and say it is required for the
  proxy’s source, not optional.
- **GitHub provider.** The OAuth app needs `read:org`; the allowlist matches the **primary** email, not a
  secondary one.
- **`--whitelist-domain`** is limited to the exact console and code hosts; a wider domain widens the
  post-login redirect and is refused.
- **code-server `config.yaml`.** Its first run writes the file `0664`; the file holds the hashed password.
  The runbook and, when `console.code_url` is set, `doctor` say `chmod 0600`.
- **Console files in the preflight.** `console.gate_secret_file`, the TLS key/cert ancestors and the
  console socket directory join the section 4 chain; `configcheck.go`/`doctor.go` gain a console path
  check, because the live `~/.config` 0775 gate refusal was not caught. `internal/console/secretfile_unix.go`
  uses the same helper.

### 10.3 Slice

**S5** carries 10.1 and the config-weakening rule; **S6** carries the 10.2 runbook/doctor text and the
code-server hint. The tests/mutants are in section 12.


## 12. Slices (six, RED-first tests and mutants)

Every slice is additive and independently reviewable; RED comes first (a failing test or a falsifiable
probe), then the code, then the mutant that must be killed. No slice changes an existing default: the new
flags/commands are opt-in (`doctor --fix`, `upgrade`, `opencode`, `config set|add|remove`,
`connect --proxy`, `console setup`), and all keep the current fences. S5 carries item 10.1; S6 the
console-install checklist.

### S1 — Path preflight, `doctor --fix`, `doctor.acknowledge` (items 3, 8)

- **Files:** a new shared `CheckPrivateChain` (e.g. `internal/security/path_chain.go`), its users in
  `cmd/cirak/configcheck.go`, `cmd/cirak/doctor.go`, `cmd/cirak/initfs.go`,
  `internal/execution/ownership_linux.go`, `internal/overlay/overlay.go`, `internal/console/secretfile_unix.go`;
  `internal/config/schema.go` for `doctor.acknowledge`; `cmd/cirak/claudesingle.go`/`claudeinit.go` for the
  acknowledgement.
- **RED tests:** temp HOME with a normal `0755 home` (not offending), `0775 .local`, `0775 .local/state`, a
  `0700` leaf → the chain names exactly `.local`/`.local/state`, not the leaf; `doctor --fix` prompt takes
  `y`, applies `go-w`, re-checks and exits 0; `n` leaves it and keeps the warning; a root-owned `0755`
  ancestor is named “not yours” and never chmodded; a symlinked component is refused; a sticky `/tmp`-like
  component is skipped; a single-member UPG `0775` is flagged with the harmless note; the console
  `gate_secret_file`/TLS/socket paths are checked; `doctor.acknowledge: [shared_account]` → `acknowledged:`
  line, exit 0; unknown token → refusal; an ack with another warning → exit 1. **Mutants:** leaf-only check;
  `chmod 0700` instead of `go-w`; follow a symlink; fix a foreign owner; ack suppresses a refusal; the
  console file omitted; lstat-then-chmod instead of `fchmod` on the `O_NOFOLLOW` descriptor.

### S2 — Admin protocol v1 and the bound-listener report (items 1, 2a)

- **Files:** `internal/admin/admin.go` (`OpHello`, `Status.Listen`, `Status.Protocol`), `cmd/cirak/main.go`
  (explicit bind + record), `cmd/cirak/admin.go` (wiring), `cmd/cirak/service_apply.go`/`unitsvc.go`/
  `doctor.go` (consume), `cmd/cirak/service.go` (status lines).
- **RED tests:** a fake server that answers legacy `INVALID_INPUT` to `hello` → the client reports
  protocol 0 and still gets the legacy `status`; a fake v1 server → `hello` then `status` with
  `listen.bound`/`tls`; a remote-mode `status` with a failing host dial and an admin socket reporting
  `bound 172.18.0.1:8444` prints the bound address and labels the dial as filtered; a local-mode `status`
  keeps the dial; no admin socket → the current wording; a `hello` to an old server writes at most one
  refused line (or none with the quiet op). **Mutants:** report the configured address instead of the bound
  one; use the dial in remote mode; send new fields in a legacy request; report “not listening” when only
  the dial failed; a second audit line per `hello`.

**As built (S2, 2026-12-08, task #984).** Protocol 1 is in `internal/admin/admin.go`: `OpHello` answers
`{"outcome":"ok","protocol":1,"version":…,"ops":["hello","status","release_guard"]}`, and it is the **quiet op** of section 3
rule 5: it writes no audit line. A legacy (rc.2 to rc.6) server refuses it with one refused line, and the client sends
`hello` once and never retries it. The hello request is exactly `{"op":"hello"}`. The status request stays byte-identical
to the legacy one. `Status` gains `protocol`, `version` and `listen` (`bound`, `tls`, `started_at`; `bound` is `unknown`
before the bind). `admin.Probe` runs hello, then status: status only when hello lists it, or as the legacy request for
protocol 0. A status refusal is an error, never a zero.

`cmd/cirak/listener.go` `bindBridge` binds with `net.Listen` before serving (`Serve`/`ServeTLS`), records the
kernel's address through `Server.SetListen`, and logs `Bridge listening on <configured> (bound <actual>, tls=…)`.
A failed bind records nothing.

`status` (`service_apply.go`) and `doctor` (`unitsvc.go` `reportListenerWithProcess`) use the report as the
verdict when it is protocol 1 and validly bound. In remote mode a failed host dial prints
`listening: unknown from the host (the process reports bound <addr>; the host dial is filtered)`, and in doctor it is
an `ok` note with `/proc/<MainPID>` corroboration. In local mode the dial stays (it proves acceptance) and is labelled
beside the report. With no socket, no answer, a legacy server or no bind yet, the wording is unchanged. The `cirak
restart` guard still sends only `status`, so a restart against an old server writes no extra refused line.
Limitations:
- A process without an in-flight reporter refuses `status`, so it gives no listener report either.
- A peer's `bound` and `version` text is printed only when it is shape-valid.

**As built, revision (task #988, review #986 A).**
- **Peer text.** `bound` is parsed with `netip.ParseAddrPort`. Any zone and port `0` are refused, and only the
  re-rendered value is printed (`renderBound`). Before this revision, a zone suffix could carry ESC, C1 and
  backspace bytes to the terminal. `version` is printed only when it matches `[A-Za-z0-9._+-]{1,64}`; otherwise the
  output says `unknown version`.
- **Local mode, report present, dial failed.** `status` says `listening: bound but not answering (…)` and
  `doctor` warns that the process "is running and bound but does not accept connections there". Neither says
  "not running", because the process has just answered on its admin socket.
- **Reported port differs from the configured one.** Both `status` and `doctor` name the configured port and
  say the config changed after the start (`cirak restart`). The failed dial is not called "filtered".
- **Server-side `hello`.** The server refuses a `hello` that carries any other field (`INVALID_INPUT`, one
  refused audit line), so "exactly `{"op":"hello"}`" holds on both sides.
- **Deviations from the design text above:**
  - **Read-only ingress.** It opens no admin socket, so `status` and `doctor` print the unchanged dial wording.
    No separate "read-only process, dial only" wording exists.
  - **Malformed `hello` answer.** An answer that is neither `ok` with protocol ≥ 1 nor the legacy refusal (for
    example a malformed or empty line) is an **error** in `admin.CallHello`, not protocol 0 as section 3 rule 1
    says. This is stricter: a peer that answers garbage is not treated as a legacy server, and no `status` is sent
    to it.
  - Line citations of `internal/admin/admin.go` in this record now name the function. Line numbers are as of
    this revision and may drift.

### S3 — `cirak upgrade` (item 2b)

- **Files:** a new `cmd/cirak/upgrade.go` + a small `internal/release` verify/extract package; reuse the
  admin hello/status and the service stop/start; `install.sh` parity test.
- **RED tests:** a local `--from-dir` (test-only, like `install.sh`) with a signed good archive → replaced,
  `.old` kept, version verified; a checksum-only archive with **no bundle** and no flag → refused; with
  `--insecure-checksum-only --yes` → refused, with the flag typed → printed/audited and allowed; a bundle
  with the wrong identity, a wrong workflow path or a ref other than `refs/tags/v*` → refused; a bundle
  whose chain does not reach the embedded trust root → refused (no network fetch); a `checksums.txt` whose
  entry does not match the archive → refused, and the archive is never hashed against an unverified
  `checksums.txt`; `cosign` only on PATH → not used; `..`/symlink member → refused; a member over the byte
  bound → refused; an older target without `--allow-downgrade` → refused; a package-manager path → the
  manager command, no write; a symlinked executable → the resolved target replaced, the link kept; an
  unknown in-flight (legacy `INVALID_INPUT`) without `--force` → refused with the exact message; the
  interactive `[y/N]` default No is printed; each printed decision (insecure path, downgrade, `[y/N]`,
  `--force`, rollback) also appears as one line in a `0600` `upgrade-audit.log` under a temp
  `$XDG_STATE_HOME`, with no secret; a start that never answers the new version → `.old` restored and
  reported; non-writable system binary → the printed system command, no sudo; the directory not passing
  the section 4 chain → refused. **Mutants:** unsigned download accepted by default; any certificate
  identity accepted; the repository name enough (workflow path/ref not checked); cosign found via PATH;
  the new file executed before verify; skip the checksum; hash the archive against an **unverified**
  `checksums.txt`; fetch the trust root over the network; treat unknown in-flight as 0; skip the post-start
  version check; install without an `O_EXCL` temp+rename; drop `.old`; a downgrade accepted silently; a
  package-manager path overwritten; a printed decision not written to the audit file or the file `0644`.

**As built (S3, PR #1052; fixes #1067 for reviews #1056 B and #1057 A).** The in-process verifier is
`internal/release` without a new `go.mod` dependency: it reads the bundle cosign v3 writes (v0.3: one
`certificate`, an ASN.1 DER signature) and the v0.1/v0.2 chain shape, and it requires a hashedrekord tlog entry
from the embedded Rekor key (`rekor.sigstore.dev`, from the public Sigstore trusted root) whose **signed entry
timestamp** verifies and whose body names this `checksums.txt` digest, signature and leaf. The certificate chain is
checked **at that integrated time**, never at the local clock (a Fulcio leaf is valid for ten minutes); an entry in the
future or outside the leaf window is refused. The real `v0.1.0-rc.6` `checksums.txt` and bundle are a test fixture.
Not verified offline, and refused rather than guessed: an inclusion proof against a signed checkpoint, the SCT, and a
bundle whose only time proof is an RFC 3161 timestamp or a Rekor v2 entry (no signed entry timestamp); a later
release can add them with new embedded material. An explicit `--version` must equal the tag the verified certificate
names (refused before any stop), and the downgrade rule applies to that verified tag; prerelease order follows semver
(`rc.10` after `rc.9`). `--insecure-checksum-only` needs `--version` (unsigned, the tag is otherwise unknown).
`--check` prints the verified tag of the latest release. The binary's directory decides writability (the running
binary itself cannot be opened for writing on Linux); `/usr/local/bin` is `install.sh --system`'s target, only
`/usr/bin/cirak` is the package path. A rollback stops the new process, restores `.old` and starts it, and
records "rollback incomplete" unless every step succeeded; with no admin socket the post-start check is said and
audited as skipped, and the final line says "not confirmed: no admin socket". A replacement that fails after the stop (a
full disk, a symbolic link at `.old`) starts the untouched previous binary again and audits `replace-failed`, saying
whether that start worked. The downgrade rule binds the default `latest` path to the verified tag too (an older,
validly signed release served as latest is refused before the stop), and a verified tag that is not `vX.Y.Z[-pre]` is
refused. The archive's members are bounded each (128 MiB) and together (192 MiB). A failed audit write after the open
refuses before the stop. The release client refuses a
non-https redirect. `--from-dir` stays a documented test and offline path; the signature is still verified.

### S4 — `cirak opencode setup` and `set-key` (item 4)

- **Files:** a new renderer (e.g. `cmd/cirak/opencode_unit.go`), `cmd/cirak/opencode_key.go`, schema keys
  if needed, a doctor check for the password/key files and the effective unit.
- **RED tests:** fake systemd runner + temp HOME → unit written with the marker, loopback, a **free
  non-default** port, the absolute binary and the first root; `--port 4096`/a bound port/`0.0.0.0`
  refused; **two files from one secret**: `opencode-password` is raw (the password plus one trailing
  newline, `0600`, `O_EXCL`) and `server.env` is `OPENCODE_SERVER_PASSWORD=<the same value>` (`0600`,
  `O_EXCL`); the unit's `EnvironmentFile=` names `server.env`; the config has
  `harness.opencode.password_file` pointing at the **raw** file, `harness.opencode.username` and the
  non-default `harness.opencode.url`; no value in output; the Cirak reader (`readSecret`) accepts the raw
  file and returns exactly the generated value, while the env-format text read as a secret returns the
  whole `OPENCODE_SERVER_PASSWORD=…` line and a fake server answers 401 for it; against a fake server an
  unauthenticated request is refused and a basic-auth request with the generated pair succeeds, and
  `setup` does not report success unless both hold; no `--no-password` and no password → refused;
  `--no-password` → the multi-user warning and no password files/keys; an unmarked existing unit →
  refused and unchanged; `--password-file` outside the deny paths or not private → refused;
  `set-key` with a fake terminal (no echo) writes `0600` via `O_EXCL`, one line, no key in stdout/stderr;
  an existing env file without `--force` → refused and not read; `--force` → replaced without a backup; a
  newline/`../x` provider/`--env-name` invalid → refused; `--stdin` prints the warning; the drop-in is
  marked and the unit restarted; a non-default port writes the config key; an empty-`EnvironmentFile=`
  drop-in is reported by doctor. **Mutants:** key/password echoed; a value in `Environment=`;
  `password_file` points at the **env-format** file (Cirak reads `OPENCODE_SERVER_PASSWORD=…` as the
  password); the unit's `EnvironmentFile=` points at the **raw** file (systemd ignores it, the server
  starts open); no password but `setup` reports success; `username` not written; unit unmarked or
  `0.0.0.0`; env file `0644`; chmod-after-write; read the existing key; path escape via the provider name;
  skip the drop-in/restart; 4096 accepted; a PATH binary; no-password silent.

### S5 — `cirak config set|add|remove` and item 10.1 (items 5, 10)

- **Files:** `cmd/cirak/config_edit.go`; reuse `internal/config.Parse`, the effective-config checker, the
  init backup/atomic helpers; `internal/config/parse.go`/`console.go` for the native array; a
  `console setup` renderer.
- **RED tests:** `add`/`remove` on the five keys, dedup/order, `set` replaces; a `console.allowed_identities`
  native array in the file, the string form in env and file, **two entries refused by the gate start** (the
  parser accepts the shape) and by `config check`, empty user/email refused, a native array in the env
  refused, the gate’s exactly-one rule; `console setup` writes `0600`, no gate
  secret/TLS; an **identity replacement** and a host addition need `--yes`, a host removal does not; an
  invalid model or a relative root → refused, file byte-identical;
  a secret key or an unknown key → refused; a config with `0644`/`0775` parent/symlink → refused; removing
  `harness.claude.deny_paths` or adding `acl.roots` → a printed warning + `--yes`; backup `0600`, final
  `0600` and valid; `--dry-run` writes nothing. **Mutants:** write without the checker; widen mode; follow a
  symlink; allow a secret key; no dedup; the gate accepts two entries; empty user accepted; setup writes
  the secret; identity replacement without `--yes`; a deny-path removal without the warning.

### S6 — Proxy snippet, identity preflight, release bytes, console-install checklist (items 6, 7, 9, 10.2)

- **Files:** `cmd/cirak/connect.go` (`--proxy` renderer + golden snippets), `cmd/cirak/service.go`
  (target line + `callerIdentity`), a new `cmd/cirak/identity.go` if needed, `.goreleaser.yaml`/
  `.github/workflows/release.yml`/`scripts/release`, `docs/deploy/CONSOLE.md`,
  `docs/deploy/CHANNELS_RUNBOOK.md`, `cmd/cirak/doctor.go`.
- **RED tests:** golden Traefik and Caddy snippets (no secret, the CA path, the origin host); a missing
  origin/TLS → refused; `$USER`/`$XDG_RUNTIME_DIR`/`$HOME` mismatch → the expected refusal and no unit
  write; `$LOGNAME` differing is a note; the macOS target line says LaunchAgent and no runtime dir; `start`
  prints the target line before the runner call; the CONSOLE.md text contains the digest-pin, `--trusted-
  proxy-ip`, `read:org`, `--whitelist-domain`, primary-email and code-server `0600` items; a `doctor`
  console check exists; a two-build archive comparison fails when `SOURCE_DATE_EPOCH` differs; the runbook
  text contains the draft rule. **Mutants:** ignore `$XDG_RUNTIME_DIR` ownership; write the unit anyway;
  print the target after the call; snippet contains the token; the archive gate compares only file lists;
  the console checklist item omitted.


## 13. Maintainer questions and the D54 answers (five)

**D54** (maintainer, 2026-12-03, recorded in #117) accepted all five recommendations; each answer is stated after its
question. No slice changes: every recommendation was the design the slices already implement.

The five numbered questions remain; **Q4 is extended, not replaced** (it now includes the `console.*`
non-secret keys of item 10 and the console setup). No D-item is changed; the P2 fixes (signed upgrade by
default, authenticated OpenCode) are recommendations in the text, not new questions. Revision 3 corrects
the wiring of those fixes (two password files, the verified-checksums binding, the audit sink) and the
console confirmation rule; it adds no question.

1. **`cirak upgrade` in the binary, or a wrapper over `install.sh --version`?** Recommend **in the binary**
   (no `curl | sh`, one verification implementation, testable; `install.sh` stays the bootstrap). The
   wrapper would still need the same signed default; the parity test keeps the two rule sets equal.
   **Decided (D54 Q1, 2026-12-03): `cirak upgrade` in the binary, signed by default;** `install.sh` stays the bootstrap and the
   parity test keeps the two rule sets equal (S3).
2. **`opencode set-key` mapping:** only a closed provider map, or a validated `--env-name` too? Recommend
   **closed map for the known providers + `--env-name` (`^[A-Z][A-Z0-9_]{1,63}$`) as the explicit escape
   hatch**, so a new provider does not block the operator but nothing arbitrary is written.
   **Decided (D54 Q2, 2026-12-03): a closed provider map plus a validated `--env-name`** (`^[A-Z][A-Z0-9_]{1,63}$`) (S4).
3. **Backend CA:** implement a root `cirak tls backend --user` now, or keep the runbook step? Recommend
   **runbook step now** (the snippet is the product's part; a CA private key should not be user-owned and a
   new privileged command needs its own review). A later ADR can add it.
   **Decided (D54 Q3, 2026-12-03): the backend CA stays a runbook step;** no privileged command now (S6 ships the proxy snippet only).
4. **`config set|add|remove` scope:** the five named list keys, the `console.*` non-secret keys (item 10),
   or every non-secret schema key? Recommend **the five + the `console.*` keys** (closed allowlist; any
   identity-pair change and a host addition with `--yes`, a host removal without; the gate secret/TLS
   never), expanded only by an ADR amendment.
   **Decided (D54 Q4, 2026-12-03): the five list keys plus the `console.*` non-secret keys;** an identity-pair change and a host
   addition need `--yes`, the gate secret and TLS are never edited by this command (S5).
5. **`doctor.acknowledge`:** a config key (persistent, printed) or a CLI flag? Recommend **the config key**
   with `doctor --no-ack` for a fresh look; the acknowledgement never suppresses a refusal.
   **Decided (D54 Q5, 2026-12-03): the `doctor.acknowledge` config key plus `doctor --no-ack`;** it never suppresses a refusal (S1).


## 14. What this ADR does not decide, and UNVERIFIED items

- **Not decided:** a migration of existing installs (the upgrade path is per-command; no automatic
  migration of a hand-written OpenCode unit), a root `tls backend` command, a provider catalog beyond the
  closed map, a second console identity (the gate keeps exactly one), and any change to the release
  signing/SBOM policy.
- **UNVERIFIED:** the exact OpenCode 1.19.4 `serve` flags (`--hostname/--port/--password`-equivalent) and
  the env var/username the server actually accepts (`OPENCODE_SERVER_PASSWORD` and the basic-auth user) —
  S4 verifies them, refuses with the detected usage if they differ, and its authenticated probe is the
  acceptance evidence; the GoReleaser `file_info.mtime` spelling — S6 step 0 builds twice and falls back
  to a tar/gzip post-process; the signature library API **and its embedded TUF trust root material** — S3
  implements and tests them; the recommendation embeds the root in the binary and refreshes it only with a
  signed release (no network fetch at upgrade time), so S3 must also pin how the root is emitted and
  rotated, and the in-process path adds the sigstore/cosign library to `go.mod` (the absolute packaged
  verifier is the dependency-free alternative, with its own embedded roots); the release identity pinning
  (the workflow path and the `refs/tags/v*` ref, not the repository alone) — S3 tests it before
  acceptance; the `hello` refused
  audit line — S2 confirms it; the `systemctl --user show` effective-EnvironmentFile comparison — S4
  doctor (UNVERIFIED until the command is available); the console-install deployment facts (`${VAR:?}`,
  `--trusted-proxy-ip`, `read:org`, `--whitelist-domain`, primary email, code-server `config.yaml`) — S6
  runbook/doctor, provider-side facts not re-run here; the live findings are the planner's, not re-run.
- **Out of scope:** the `.local/share` contents themselves, the proxy's TLS/certificate lifecycle, a
  multi-user console (the one-identity rule), and anything that would read a credential or write a
  foreign/system file. No slice prints, logs, commits or reads a secret value.

**Disposition:** ACCEPTED (D54, 2026-12-03), revision 3 (task #899) plus the status and the recorded answers (task #918). The six slices
become implementable tasks; each still needs its own review (A and C on the security-relevant items). No D-item is changed.
