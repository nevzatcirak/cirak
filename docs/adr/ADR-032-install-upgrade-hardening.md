# ADR-032: Install and upgrade hardening from the live findings (PROPOSED)

Date: 2026-12-03. Status: **PROPOSED** — design only: this document changes no code, no deployment, no
unit, no release and no other ADR. Every slice of section 11 takes effect only when it is accepted and
merged. Maintainer direction **2026-12-03** (verbatim): "Sürekli karşılaştığımız hatalara göre
installation yapımızı da iyileştirecek tasklar çıkar." The nine findings below all happened on the live
host (user `cirak`, `v0.1.0-rc.1` → `rc.4`, `cirak.nevzatcirak.com`); the goal is that the next operator
gets through them without the desk. Mandatory reviewers: **C** (B authored) and **A** for items 2, 4 and 7
(security-relevant).

Base inspected: `main` `c6d4ab9` (2026-12-03). Evidence marking follows ADR-030: **OBSERVED** = reproduced
on the live host or in the repository (the live findings are the planner's, not re-run by this document);
**DOCUMENTED** = an official page or the installed source, cited; **UNVERIFIED** = neither, and the slice
that must verify it is named.

## 0. Summary of the recommendations

1. **Listener truth.** Report the address the process actually bound over the **admin socket** (it knows
   `net.Listener.Addr()`); `status`/`doctor` use it in remote mode and keep the TCP dial for local mode
   (section 2).
2. **Versioned admin handshake and one upgrade command.** `hello {protocol, version, ops}` first, then
   `cirak upgrade [--version vX]` that downloads and verifies (the `install.sh` rules), checks in-flight
   through whatever the old process supports, replaces the binary atomically, restarts and verifies the new
   version (section 3).
3. **Permission preflight with an offered fix.** One shared per-component path check; `doctor --fix` and
   `init --claude` list every caller-owned group/other-writable component and offer `chmod go-w` (y/N);
   foreign and system directories are never touched (section 4).
4. **OpenCode as a user service, key handled without echo.** `cirak opencode setup` writes a marked user
   unit (loopback only, first root as cwd) and `cirak opencode set-key <provider>` writes a 0600 env file
   in the default deny path through a marked drop-in; the key is never printed, never in argv and never read
   back (section 5).
5. **Config edits without JSON by hand.** `cirak config set|add|remove` for the documented list keys,
   validated by the same checker the start uses, with a backup and an atomic write (section 6).
6. **Reverse proxy snippet; CA stays a runbook step.** `cirak connect --proxy traefik|caddy` prints the
   route/transport snippet; backend CA and certificate generation stay in the root-side runbook (the CA key
   never belongs to the user's home) (section 7).
7. **User and manager preflight.** Refuse a user-unit write when `$USER`/`$XDG_RUNTIME_DIR` disagree with
   the euid; `start`/`status` print the target user and manager before acting (section 8).
8. **Doctor acknowledgement, not a permanent warning.** `doctor.acknowledge: ["shared_account"]` turns the
   dedicated-account warning into an `acknowledged:` line and lets a clean host exit 0; it never suppresses
   a refusal (section 9).
9. **Release hygiene.** Pin `SOURCE_DATE_EPOCH`/archive mtimes and add a two-build archive-bytes gate;
   document that a draft is invisible to `releases/latest`, so a "missing release" is never a reason to
   re-run the tag (section 10).

Six slices carry all nine items (section 11); the five maintainer questions with recommendations are
section 12.

## 1. Evidence base

| # | Live finding (planner-provided, OBSERVED) | Code today |
| --- | --- | --- |
| 1 | Behind `hb-firewall --instance cirak`, only Traefik may reach `172.18.0.1:8444`; `status`/`doctor` dial from the host and print `listening: no` while the Bridge logs `Bridge listening`. | `cmd/cirak/service_apply.go:142-160` (dial of `probeAddress`); `cmd/cirak/unitsvc.go:430-456` (doctor probe); `cmd/cirak/main.go:239-256` (bind inside `ListenAndServe`). |
| 2 | rc.3's admin socket answers `status` with `INVALID_INPUT`, so rc.4's `restart` refuses without `--force`; rc.2 had no socket. | `internal/admin/admin.go:268-286` (`DisallowUnknownFields`), `:290-299` (status and unknown op), `cmd/cirak/service.go:544-566` (guard). |
| 3 | `~/.local`, `~/.local/state`, `~/.local/share` were 0775 (umask-002 installers) → three failed starts. | `cmd/cirak/configcheck.go:581-600` (leaf only), `internal/execution/ownership_linux.go:22-43`, `internal/overlay/overlay.go:207-230`, `cmd/cirak/initfs.go:52-73`. |
| 4 | Hand-written `opencode.service` + drop-in + env file; the key landed outside the deny list once; a `nohup` server died on shell exit. | `cmd/cirak/unit.go` (marked units, `cirak` only); `cmd/cirak/opencodeunit.go` (read-only scan); `cmd/cirak/claudesingle.go:407` (default deny paths). |
| 5 | The model allowlist was edited with a Python one-liner. | `internal/config/schema.go:60-120` (closed keys), `internal/config/parse.go:84`, `internal/config/file.go:18-70`; no write path. |
| 6 | Backend CA/cert and the Traefik snippet were manual; once the CA key landed in the user's home. | `cmd/cirak/connect.go:129-430`, `cmd/cirak/connect_cert.go:1-110` (loopback origin cert for the tunnel), `docs/deploy/TRAEFIK_PRIVATE_BACKEND.md`. |
| 7 | Pasted blocks ran as the wrong user after `machinectl shell`; a root user unit was created and crash-looped. | `cmd/cirak/service.go:196-245` (`kind`), `:316-390` (no target line before acting). |
| 8 | The permanent "dedicated account recommended" warning keeps `doctor` at exit 1. | `cmd/cirak/claudesingle.go:437-464` (`claudeAccountWarning`), `cmd/cirak/claudeinit.go:317-321` (warn), `cmd/cirak/configcheck.go:46-70` (counters). |
| 9 | Archives differ between attempts of the same commit; a draft release was not where the runbook said to look. | `.goreleaser.yaml:29` (`mod_timestamp` already set), `:109`/`:120` (SBOM/sign), `scripts/release/reproduce.sh` (binary only), `check-archives.sh` (binaries/checksums only), `.github/workflows/release.yml:131-171`. |

The product already has the right fences for most of these (a private admin socket peer-checked by uid, a
closed config schema, marked service files, a read-only doctor). The recommendations extend those fences;
none weakens one.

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
| (b) | New fields on the existing `status` request. | **Rejected.** Old servers refuse unknown fields (`DisallowUnknownFields`, `internal/admin/admin.go:277-281`), so a newer client would break the very check it needs. |
| (c) | A minimal `hello` op first, then only the ops the server advertises; a client-side degrade to legacy `status` and then to “unknown”. `cirak upgrade` in the binary. | **Recommended.** The request that must work on old servers (`{"op":"hello"}` and `{"op":"status"}`) carries no new field; the upgrade is one verified command with a clear fallback. |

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

### Recommendation — `cirak upgrade`

`cirak upgrade [--version vX] [--check] [--dry-run] [--force] [--yes] [--verify=auto|require]`

1. **Target.** `--version` (validated `v[0-9]…`, no shell metacharacters) or the `releases/latest`
   redirect. No GitHub API token; only `https://github.com/nevzatcirak/cirak/releases`.
2. **Download and verify.** Fetch `cirak_<os>_<arch>.tar.gz`, `checksums.txt` and
   `checksums.txt.sigstore.json` for the tag into a `0700` temp dir; require the sha256 match (always) and
   the cosign bundle when `cosign` is present or `--verify=require`; refuse on any missing/mismatch. This
   is the `install.sh:1-…` contract, re-implemented in Go so it is testable without `curl | sh`; a parity
   test keeps the two rule sets equal.
3. **Extract safely.** Only the `cirak` member; refuse `..`, absolute paths, symlinks, hardlinks and a
   member larger than the archive's declared bound.
4. **In-flight.** `hello` → `status` → unknown. Unknown requires `--force` or an interactive `[y/N]`; it is
   never treated as 0.
5. **Stop and replace.** The existing stop guard; replace `os.Executable()` via a same-directory temp +
   `rename` (preserve `0755`), keep `<exe>.old` for rollback, and verify the new file with
   `cirak version` (the only execution before start). A non-writable `/usr/bin/cirak` is refused with the
   exact system-install command (package or `install.sh --system`) instead of `sudo`.
6. **Start and verify.** Start, poll `hello`/`status` until the new `version` answers (bounded, e.g. 30 s);
   on failure restore `<exe>.old`, start it, and print what happened. `--check` prints current/latest only;
   `--dry-run` stops before download.
7. **Fallback text.** Every failure ends with the manual path: `install.sh --version vX` + `cirak restart`
   (or the package command), never with “unknown, try again”.

### Security notes

The tool never prints or logs a token; the release URL is fixed to the repository and `https`; the
checksum is compared before extraction, and the cosign identity is the release workflow's own
(`install.sh` pattern). `--force` is explicit and printed. The upgrade replaces only the caller's own
binary; the system path is a printed instruction, not an escalation. Rollback keeps the previous binary in
the same directory, mode `0755`, not world-writable.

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
  `overlay.openDir`, `initfs.checkTargetDir` and the doctor's lifecycle checks, so the rules cannot drift.
- `doctor --fix [--yes] [--dry-run]`: for each **caller-owned** offending component, prompt
  `chmod go-w <path>? [y/N]` (default No), apply only `chmod o-w,g-w` (keep owner `rwx`, keep the rest),
  re-stat, print the change; with `--yes` apply all; with `--dry-run` print the list and change nothing.
  Foreign or root-owned components are printed with “not yours; ask its owner” and never modified.
  Symlinks are refused, not followed.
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
| (c) | `cirak opencode setup` + `set-key`: a marked user unit, a marked drop-in, a 0600 env file inside the default deny path, restart. | **Recommended.** Minimal privilege, no secret in the unit/journal/argv, and the existing unit reader (`opencodeunit.go`) then sees the source it should protect. |

### Recommendation

- `cirak opencode setup [--port N] [--unit NAME]`: write `$XDG_CONFIG_HOME/systemd/user/opencode.service`
  (default; `--unit` validated like `systemUnitUserPattern`) with a new marker
  `Written by "cirak opencode setup"`; `ExecStart=<opencode> serve --hostname 127.0.0.1 --port N`
  (`N` 1024–65535, default 4096; `0.0.0.0` refused), `WorkingDirectory=<first acl root>` (must exist and be
  admitted), `Restart=on-failure`, `WantedBy=default.target`; no `Environment=` value that could hold a key.
  An existing unmarked unit is never overwritten: print its path and stop. Verify the installed
  `opencode serve --help` accepts the flags (UNVERIFIED for 1.19.4 in this document; the slice refuses with
  the detected usage if not). Print the `loginctl enable-linger "$USER"` hint (a system-level action cirak
  never runs).
- `cirak opencode set-key <provider>`: a closed provider→variable map for the providers the installed
  OpenCode lists (`anthropic`→`ANTHROPIC_API_KEY`, `openai`→`OPENAI_API_KEY`,
  `openrouter`→`OPENROUTER_API_KEY`, `google`→`GOOGLE_GENERATIVE_AI_API_KEY`, `groq`→`GROQ_API_KEY`,
  `deepseek`→`DEEPSEEK_API_KEY`, `xai`→`XAI_API_KEY`; exact names verified in the slice against
  `GET /config/providers`/the docs) plus an explicit `--env-name` validated
  `^[A-Z][A-Z0-9_]{1,63}$` for the rest. Read the value **without echo** from the terminal (no argv, no
  stdin pipe unless `--stdin` is explicit), refuse a newline/NUL/control character, write
  `~/.config/opencode/<provider>.env` as one `NAME=value` line with mode `0600` via a temp file + rename;
  if the file exists, refuse unless `--force`, and **never read it** (no backup of an old key). Write or
  refresh the marked drop-in `opencode.service.d/zz-cirak-key.conf` with
  `EnvironmentFile=%h/.config/opencode/<provider>.env`, `daemon-reload`, `restart opencode.service`,
  verify active, and (for a non-default port) print the exact `harness.opencode.url` key to set.
- Both commands print what they did (paths, unit, port), never a value; both refuse when the unit is not
  one cirak wrote.
- The default deny path already covers `~/.config/opencode` (`cmd/cirak/claudesingle.go:407`); add a doctor
  check that the env file is `0600`, owned by the caller, and (in single_user) under an effective deny path.

### Security notes

The key never appears in the unit, the journal, the process argv, the config JSON or an error message; the
env file is `0600` and not in a group-writable directory; the drop-in is marked and replaceable only by the
same command; a foreign `opencode.service` or env file is left alone. `set-key` never reads an existing key
(only `Lstat`s the path). The service binds loopback only; the operator's password, if any, is another
`EnvironmentFile=` the operator creates, not something this command prints.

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
  `harness.claude.deny_paths`, `harness.claude.models` — exactly the keys the finding names. `set` replaces
  a list (split by the key's `ListForm`), `add`/`remove` one element (dedup, order kept); removing the last
  element writes the explicit unset `[]`, which the start then judges. A secret-bearing key (token, TLS
  key, gate secret, password files) and any key outside the allowlist is refused with a one-line reason.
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
  - `$USER` and `$LOGNAME` (when set) must equal the euid's account name; a mismatch is a refusal for any
    write into a **user** manager (`start`, `opencode setup`, user-unit drop-ins): “you are uid N
    (<name>) but $USER=<x>; run as <name> or use the system command”.
  - `$XDG_RUNTIME_DIR` (when set) must be owned by the euid, mode `0700`, and end in `/<uid>` (e.g.
    `/run/user/1000`); otherwise the user manager is not the caller's: refuse writing a user unit (systemd
    itself would reject or use a foreign runtime).
  - `$HOME` must be the euid's home (the account database): a mismatch is a refusal for `init --claude`,
    `opencode set-key` and config writes.
- `start` and `status` print one line first: `target: user <name> (uid N); systemd --user (unit
  cirak.service)`; root: `target: root (uid 0); system manager (unit cirak-root.service)`; no manager:
  `target: user <name> (uid N); foreground`. The line is printed before `enable --now` and before any
  write; `--quiet` is not added (the line is the fix for the finding).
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

## 11. Slices (six, RED-first tests and mutants)

Every slice is additive and independently reviewable; RED comes first (a failing test or a falsifiable
probe), then the code, then the mutant that must be killed. No slice changes an existing default: the new
flags/commands are opt-in (`doctor --fix`, `upgrade`, `opencode`, `config set|add|remove`,
`connect --proxy`), and all keep the current fences.

### S1 — Path preflight, `doctor --fix`, `doctor.acknowledge` (items 3, 8)

- **Files:** a new shared `CheckPrivateChain` (e.g. `internal/security/path_chain.go`), its users in
  `cmd/cirak/configcheck.go`, `cmd/cirak/doctor.go`, `cmd/cirak/initfs.go`,
  `internal/execution/ownership_linux.go`, `internal/overlay/overlay.go`; `internal/config/schema.go` for
  `doctor.acknowledge`; `cmd/cirak/claudesingle.go`/`claudeinit.go` for the acknowledgement.
- **RED tests:** temp HOME with a normal `0755 home` (not offending), `0775 .local`, `0775 .local/state`, a
  `0700` leaf → the chain names exactly `.local`/`.local/state`, and not the leaf; `doctor --fix` prompt takes `y`, applies `go-w`,
  re-checks and exits 0; `n` leaves it and keeps the warning; a root-owned `0755` ancestor is named “not
  yours” and never chmodded; a symlinked component is refused; a sticky `/tmp`-like component is skipped;
  `doctor.acknowledge: [shared_account]` → `acknowledged:` line, exit 0; unknown token → refusal; an ack
  with another warning → exit 1. **Mutants:** leaf-only check; `chmod 0700` instead of `go-w`; follow a
  symlink; fix a foreign owner; ack suppresses a refusal.

### S2 — Admin protocol v1 and the bound-listener report (items 1, 2a)

- **Files:** `internal/admin/admin.go` (`OpHello`, `Status.Listen`, `Status.Protocol`), `cmd/cirak/main.go`
  (explicit bind + record), `cmd/cirak/admin.go` (wiring), `cmd/cirak/service_apply.go`/`unitsvc.go`/
  `doctor.go` (consume), `cmd/cirak/service.go` (status lines).
- **RED tests:** a fake server that answers legacy `INVALID_INPUT` to `hello` → the client reports
  protocol 0 and still gets the legacy `status`; a fake v1 server → `hello` then `status` with
  `listen.bound`/`tls`; a remote-mode `status` with a failing host dial and an admin socket reporting
  `bound 172.18.0.1:8444` prints the bound address and labels the dial as filtered; a local-mode `status`
  keeps the dial; no admin socket → the current wording. **Mutants:** report the configured address
  instead of the bound one; use the dial in remote mode; send new fields in a legacy request; report
  “not listening” when only the dial failed.

### S3 — `cirak upgrade` (item 2b)

- **Files:** a new `cmd/cirak/upgrade.go` + a small `internal/release` verify/extract package; reuse the
  admin hello/status and the service stop/start; `install.sh` parity test.
- **RED tests:** a local `--from-dir` (test-only, like `install.sh`) with a good archive → replaced,
  `.old` kept, version verified; checksum mismatch → nothing written, exit 1; missing cosign with
  `--verify=require` → refused; `..`/symlink member → refused; unknown in-flight (legacy `INVALID_INPUT`)
  without `--force` → refused with the exact message; with `--force` → proceeds; a start that never
  answers the new version → `.old` restored and reported; non-writable system binary → the printed system
  command, no sudo. **Mutants:** skip checksum; treat unknown in-flight as 0; skip the post-start version
  check; install without a temp+rename; drop `.old`.

### S4 — `cirak opencode setup` and `set-key` (item 4)

- **Files:** a new renderer (e.g. `cmd/cirak/opencode_unit.go`), `cmd/cirak/opencode_key.go`, schema keys
  if needed (`opencode` has no new config key), a doctor check for the env file.
- **RED tests:** fake systemd runner + temp HOME → unit written with the marker, loopback, port and the
  first root; an unmarked existing unit → refused and unchanged; `--port 0`/`80`/`65536`/`0.0.0.0` refused
  (65535 is valid);
  `set-key` with a fake terminal (no echo) writes `0600`, one line, no key in stdout/stderr; an existing
  env file without `--force` → refused and not read; `--force` → replaced without a backup; a newline in
  the value → refused; the drop-in is marked and the unit restarted; a non-default port prints the config
  key. **Mutants:** key echoed; key in `Environment=`; unit unmarked or `0.0.0.0`; env file `0644`; read
  the existing key; skip the drop-in/restart.

### S5 — `cirak config set|add|remove` (item 5)

- **Files:** `cmd/cirak/config_edit.go`; reuse `internal/config.Parse`, the effective-config checker and
  the init backup/atomic helpers (shared).
- **RED tests:** `add`/`remove` on the five keys, dedup/order, `set` replaces; an invalid model or a
  relative root → refused, file byte-identical; a secret key or an unknown key → refused; a config with
  `0644`/`0775` parent/symlink → refused; backup written `0600`, final file `0600` and valid; `--dry-run`
  writes nothing. **Mutants:** write without the checker; widen mode; follow a symlink; allow a secret key;
  no dedup.

### S6 — Proxy snippet, identity preflight, release bytes (items 6, 7, 9)

- **Files:** `cmd/cirak/connect.go` (`--proxy` renderer + golden snippets), `cmd/cirak/service.go`
  (target line + `callerIdentity`), a new `cmd/cirak/identity.go` if needed, `.goreleaser.yaml`/
  `.github/workflows/release.yml`/`scripts/release`, `docs/deploy/CHANNELS_RUNBOOK.md`.
- **RED tests:** golden Traefik and Caddy snippets for a fixed config (no secret, the CA path, the origin
  host); a missing origin/TLS → refused; `$USER`/`$XDG_RUNTIME_DIR`/`$HOME` mismatch → the expected
  refusal and no unit write; `start` prints the target line before the runner call; a two-build archive
  comparison in the test harness (a small fixture, not the real release) fails when `SOURCE_DATE_EPOCH`
  differs; the runbook text contains the draft rule. **Mutants:** ignore `$XDG_RUNTIME_DIR` ownership;
  write the unit anyway; print the target after the call; snippet contains the token; the archive gate
  compares only file lists.

## 12. Maintainer questions (five, with recommendations)

1. **`cirak upgrade` in the binary, or a wrapper over `install.sh --version`?** Recommend **in the binary**
   (no `curl | sh`, one verification implementation, testable; `install.sh` stays the bootstrap). The
   parity test keeps the two rule sets equal.
2. **`opencode set-key` mapping:** only a closed provider map, or a validated `--env-name` too? Recommend
   **closed map for the known providers + `--env-name` (`^[A-Z][A-Z0-9_]{1,63}$`) as the explicit escape
   hatch**, so a new provider does not block the operator but nothing arbitrary is written.
3. **Backend CA:** implement a root `cirak tls backend --user` now, or keep the runbook step? Recommend
   **runbook step now** (the snippet is the product's part; a CA private key should not be user-owned and a
   new privileged command needs its own review). A later ADR can add it.
4. **`config set|add|remove` scope:** the five named list keys, or every non-secret schema key? Recommend
   **the five first** (closed allowlist), expanded only by an ADR amendment; secret keys never.
5. **`doctor.acknowledge`:** a config key (persistent, printed) or a CLI flag? Recommend **the config key**
   with `doctor --no-ack` for a fresh look; the acknowledgement never suppresses a refusal.

## 13. What this ADR does not decide, and UNVERIFIED items

- **Not decided:** a migration of existing installs (the upgrade path is per-command; no automatic
  migration of a hand-written OpenCode unit), a root `tls backend` command, a provider catalog beyond the
  closed map, and any change to the release signing/SBOM policy.
- **UNVERIFIED:** the exact OpenCode 1.19.4 `serve` flags (`--hostname/--port`) — S4 verifies them and
  refuses with the detected usage if they differ; the GoReleaser `file_info.mtime` spelling — S6 step 0
  builds twice and falls back to a tar/gzip post-process; the systemd 258+ user-credstore path is not part
  of this ADR (see ADR-021 A1); the live findings are the planner's, not re-run here.
- **Out of scope:** the `.local/share` contents themselves, the proxy's TLS/certificate lifecycle, and
  anything that would read a credential or write a foreign/system file. No slice prints, logs, commits or
  reads a secret value.

**Disposition:** PROPOSED. After review by C (and A for items 2, 4, 7), the maintainer accepts or rejects
each item; only then do the six slices become implementable tasks.
