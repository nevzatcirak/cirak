# rc.8: upgrade from rc.7 and live check (operator runbook)

Status: READY, not executed. Worker B (task #1143; review fixes #1148), from `main` at `530ecda`, re-checked at `5ef9f68`. Every command below is cited as `file:line` on that
commit. **Every expected output of a live step is UNVERIFIED**: it is read from the source and the tests, not seen on a host. Each check
ends with a verdict line for you to fill in: `PASS`, `FAIL` (with what you saw) or `NOT RUN`.

Scope: one host that runs rc.7 as a systemd **user** service (`cirak.service`, optionally `cirak-console.service`) with code-server.
Nothing here edits a unit, a drop-in, `/etc` or a configuration file; `sudo` appears only if you choose `install.sh --system`.

Never paste a token, a password or the content of a password file into a chat, a screenshot or this document.

## 0. Before you start

1. Note the running version and state (the record for a rollback):
   ```sh
   cirak version
   cirak status
   ```
   `cirak status` prints `config:`, `listen:`, `mode:`, `token expiry:`, `sessions:` and the running line (`cmd/cirak/service.go:633-675`).
2. In the console, confirm that no session is `Running` or `Waiting for permission` that you care about: the restart in step 1.3 stops
   the Bridge, and an execution in flight is lost.

Verdict: `____`

## 1. Upgrade from rc.7

### 1.1 Install the rc.8 binary, signature required

```sh
curl -fsSL https://github.com/nevzatcirak/cirak/releases/download/v0.1.0-rc.8/install.sh -o install.sh
CIRAK_VERIFY=require sh install.sh --version v0.1.0-rc.8
```

- `install.sh` is a release asset (`.goreleaser.yaml:107`; read it before you run it, as `docs/QUICKSTART.md:32-33` does). Options and environment: `install.sh:4-5`, `install.sh:20-34`. `CIRAK_VERIFY` accepts only `auto` or `require` (`install.sh:94-97`).
- With `require`, a missing `cosign` or a release without a cosign bundle is an error, not a note (`install.sh:206-225`): install `cosign`
  first.
- Nothing is unpacked or run before the sha256 and cosign checks (`install.sh:200-227`). The file is replaced atomically in
  `$HOME/.local/bin/cirak` (`install.sh:254-260`); `--system` installs to `/usr/local/bin` with one `sudo install` (`install.sh:246-253`).
- Optional first: `sh install.sh --dry-run --version v0.1.0-rc.8` prints the plan and downloads nothing (`install.sh:135-150`).

**Expected (UNVERIFIED):**
```
verified: sha256 ok; cosign bundle ok (identity ^https://github\.com/nevzatcirak/cirak/\.github/workflows/release\.yml@refs/tags/v, issuer https://token.actions.githubusercontent.com)
cirak v0.1.0-rc.8 installed to /home/<you>/.local/bin/cirak (replaced v0.1.0-rc.7)
```
(`install.sh:213`, `install.sh:263`; the version text is whatever `cirak version` prints, `install.sh:234`.) A failure ends with
`install.sh: <reason>` and exit 1 (`install.sh:38-41`); nothing was installed.

Verdict: `____`

### 1.2 See the stale units

The service still runs the rc.7 binary (the kernel shows it as a deleted file). Before the restart:

```sh
cirak status
```

**Expected (UNVERIFIED)**, one line per cirak user unit (`cmd/cirak/staleunits.go:110-130`, called from `cmd/cirak/service.go:675`):
```
stale: cirak.service runs a replaced binary (installed: v0.1.0-rc.8): run `cirak restart`
stale: cirak-console.service runs a replaced binary (installed: v0.1.0-rc.8): run `cirak restart`
```
These lines appear only in the systemd user scope (`cmd/cirak/staleunits.go:112-114`). A unit whose process cannot be read prints
`unit <name>: active (binary not checked)` (`cmd/cirak/staleunits.go:125-126`).

Verdict: `____`

### 1.3 Restart

```sh
cirak restart
```

- `restart` stops through the restart guard, starts, then restarts every other cirak user unit that still runs the replaced binary
  (`cmd/cirak/service.go:304-326`, `cmd/cirak/staleunits.go:86-107`).
- It refuses while an execution is in flight: `<n> execution(s) in flight; use --force to stop anyway` (`cmd/cirak/service.go:574-579`).
- It also refuses when it cannot ask the running process, for example an rc.7 process that predates the admin socket
  (`cmd/cirak/service.go:561-572`).
- **Only after you checked step 0.2 again**, override with:
  ```sh
  cirak restart --force
  ```
  (`--force`: `cmd/cirak/service.go:123`.)

**Expected (UNVERIFIED):** the restart, then for each other stale unit
`restarted cirak-console.service (it ran the replaced binary)` (`cmd/cirak/staleunits.go:104`). A unit that could not be restarted is an
error that names `systemctl --user restart <unit>` (`cmd/cirak/staleunits.go:102`).

### 1.4 Confirm

```sh
cirak version
cirak status
```

**Expected (UNVERIFIED):** `cirak version` prints rc.8; `cirak status` shows `unit cirak.service: current` and
`unit cirak-console.service: current` (`cmd/cirak/staleunits.go:123-124`) and **no** `stale:` line. If `cirak status` prints
`cirak is running with an older config than the file on disk; run cirak restart to apply it ...` (`cmd/cirak/service_apply.go:35`), run
`cirak restart` once more.

Verdict: `____`

## 2. The attach extension (code-server)

The `.vsix` is **not** a release asset (no release workflow builds it); you build it from the repository at the `v0.1.0-rc.8` tag. It
is a build output and is never committed (`extension/cirak-attach/README.md:24`).

### 2.1 Build and check the pinned artifact (Node required)

```sh
git clone --branch v0.1.0-rc.8 https://github.com/nevzatcirak/cirak.git cirak-rc8
cd cirak-rc8/extension/cirak-attach
node --version
node build.mjs --check
node build.mjs
```

- **Node 22.13 or later**, no package manager, no network (`extension/cirak-attach/README.md:17-22`, `extension/cirak-attach/build.mjs:7`).
  The pin was made with **Node 24** (`extension/cirak-attach/PINNED.json:4`): use Node 24. Whether Node 22 produces the same bytes is
  UNVERIFIED; `--check` tells you.
- `--check` rebuilds and compares with `PINNED.json`; exit 1 on a difference (`extension/cirak-attach/build.mjs:137-143`).
- `node build.mjs` writes `dist/cirak-attach-0.1.0.vsix` and `dist/PROVENANCE.json` and prints the sha256
  (`extension/cirak-attach/build.mjs:144-155`).

**Expected (UNVERIFIED):** `ok <sha256>`, where `<sha256>` is the `sha256` of `PINNED.json` **at the `v0.1.0-rc.8` tag** (that is the
comparison `--check` makes), then that sha256 again from the plain build. Compare it yourself with
`grep sha256 PINNED.json` in the same checkout, and with `AttachExtensionSHA256` in `internal/console/extension_pin.go` of the
same tag (`cirak.cirak-attach`, `0.1.0`): all three must be the same 64 hex characters. A different value, or `--check` exiting 1,
means STOP. Do not compare with a hash written in this document.

Verdict: `____`

### 2.2 Install into code-server

```sh
cirak console install-extension --vsix "$PWD/dist/cirak-attach-0.1.0.vsix"
cirak console install-extension --check
```

- Usage: `cmd/cirak/console.go:26`. code-server is found on `PATH`, or pass `--code-server /abs/path` (`cmd/cirak/console.go:196-212`).
- The file must be a regular file (a link is refused) whose sha256 is the pin, or it is refused with `... is not the pinned artifact ...`
  (`cmd/cirak/console.go:147-153`). code-server gets a private copy of the hashed bytes (`cmd/cirak/console.go:168-176`).
- The install is confirmed by code-server's own extension list (`cmd/cirak/console.go:180-184`).

**Expected (UNVERIFIED):**
```
installed cirak.cirak-attach@0.1.0 into code-server (pinned sha256 <the full 64-hex pin of step 2.1>)
workspace trust: code-server opens a folder in Restricted Mode until you trust it, ...
attach extension 0.1.0 is installed in code-server (cirak.cirak-attach)
```
(`cmd/cirak/console.go:185`, `cmd/cirak/console.go:113-115`, `cmd/cirak/console.go:244`.) `--check` otherwise says `attach extension
missing: ...` or `attach extension outdated (...)` with the install command (`cmd/cirak/console.go:238`, `cmd/cirak/console.go:241`).

Verdict: `____`

### 2.3 Scoped workspace trust

In code-server, trust **only** the lifecycle roots: "Manage Workspace Trust" on a lifecycle root, or its parent. **Never** set
`security.workspace.trust.enabled=false`; cirak does not change code-server's settings (`cmd/cirak/console.go:113-115`). In Restricted
Mode the extension is inactive, because it runs a terminal.

**Expected (UNVERIFIED):** a session folder under a trusted root opens without the Restricted Mode banner; a folder outside every
lifecycle root still shows it.

Verdict: `____`

### 2.4 Extension settings

Set them in code-server's user settings (`extension/cirak-attach/README.md:5-15`): `cirakAttach.consoleUrl`, `cirakAttach.opencodeBinary`,
`cirakAttach.opencodeUrl`, `cirakAttach.opencodePasswordFile` (and `cirakAttach.opencodeUsername` only if it is not `opencode`); for Claude,
`cirakAttach.claudeBinary` and `cirakAttach.claudeConfigDir`. There are no defaults for URLs or paths. The password file is a path
(`0600`, yours), never the password.

`cirak console install-extension --print-settings` (task #1185) prints these keys from the effective configuration as JSON for code-server's
settings.json (no secret: the password stays a file path) and names, on stderr, each key it cannot print. On a host whose dashboard is a Unix
socket it cannot print `cirakAttach.consoleUrl` and exits 1: ADR-037 DESIGN-QUESTION 2. **rc.8 finding (2026-12-13):** the link opens the
folder but no attach terminal, because code-server delivers no page query to an extension (ADR-037 DESIGN-QUESTION 1); L1 to L4 below stay
UNVERIFIED until both questions are decided.

**After rc.8: the folder picker and the dashboard socket (task #1201, D72 items 1 and 2; not in the `v0.1.0-rc.8` tag).** The cites of this
paragraph are on the task's PR head, not on the commit named at the top. Build the extension from `main` after that PR is merged (the pin
changed: `extension/cirak-attach/PINNED.json`, `internal/console/extension_pin.go`) and install it as in 2.2. Then:
1. `cirak console install-extension --print-settings` on the rc.8 host prints `"cirakAttach.consoleSocket": "<dashboard.socket>"` and no
   `consoleUrl`, and no longer exits 1 for the console (`cmd/cirak/console_settings.go:81`). Put it in code-server's settings.json; leave
   `cirakAttach.consoleUrl` unset (exactly one of the two, `extension/cirak-attach/src/core.ts:348`).
2. code-server must run as the Bridge's user: the extension refuses a socket that is not yours, not `0600`, not in a `0700` directory of yours,
   or a link (`extension/cirak-attach/src/core.ts:377`).
3. Open a trusted session folder whose only session is **Idle**. **Expected (UNVERIFIED):** a notification `Cirak: opencode session <id> of
   this folder is idle and can be attached as a writer.` with the button `Attach to opencode:<id>`; the button leads to the usual writer
   confirmation of L1 (`extension/cirak-attach/src/extension.ts:251`). Several idle sessions give a quick pick; a busy one gives the L2 banner
   with only "Tell me when it is idle" (over the socket there is no console page to open); a folder with no session shows nothing.

Verdict (folder picker): `____`

## 3. Live check list

The "Open in VS Code" link of a session's page carries `&harness=<h>&session=<id>` (`internal/console/deeplink.go:138-149`) and appears
in the detail header when `console.code_url` is set (`internal/dashboard/shell.go:184`; keys `internal/config/schema.go:126-128`).

### L1. OpenCode attach, idle session: writer

1. Pick an OpenCode session that the console shows as **Idle**.
2. Click "Open in VS Code" on its page.

**Expected (UNVERIFIED):** a confirmation `Attach to opencode session <id> as a writer? Cirak and you must not write to it at the same
time.` (`extension/cirak-attach/src/extension.ts:123-127`). Only on the explicit choice, and after one more check, a terminal opens with
`opencode attach <harness.opencode.url> --session <id>` (`extension/cirak-attach/src/core.ts:217-229`; the attach decision is `extension/cirak-attach/src/core.ts:123`). The session reads `idle`, holds no
Bridge guard and has no execution.

Verdict: `____`

### L2. OpenCode attach, busy session: watch-only and take-over text

1. Send a long prompt to an OpenCode session from Chat, so that it is **Running**.
2. Click "Open in VS Code" on its page.

**Expected (UNVERIFIED):** no terminal. A banner (`extension/cirak-attach/src/core.ts:126-133`):
```
This session is busy: Cirak is running a prompt in it (execution <id>). A writer attach is withheld.
To take over, interrupt the run from Chat with the interrupt_execution tool (execution <id>), then open this link again.
The extension never interrupts a run itself.
```
with two choices, "Open the session detail" and "Tell me when it is idle" (`extension/cirak-attach/src/extension.ts:60-61`). "Tell me
when it is idle" reads the console every 5 s, at most 60 times (5 minutes) (`extension/cirak-attach/src/extension.ts:58-59`). Once the
run ends, it offers the writer attach again through the same confirmation as L1 (`extension/cirak-attach/src/extension.ts:114`).

Also try a session **Waiting for permission**: the banner says a permission request is waiting and names `reply_permission` or
`interrupt_execution` (`extension/cirak-attach/src/core.ts:135-143`).

Verdict: `____`

### L3. Claude attach and the resume hint

1. Open a Claude Code session's page in the console.

**Expected (UNVERIFIED):** a "Terminal commands" card with `claude --resume <uuid>` and a Note: `Do not resume a session in a terminal
while Cirak is running a prompt in it: Cirak does not prevent it (ADR-021 D14 Q1, a residual risk the operator accepts).`
(`internal/dashboard/session_extras.go:28`, `internal/dashboard/session_extras.go:33-35`.)

2. Click "Open in VS Code" on an **idle** Claude session.

**Expected (UNVERIFIED):**
- **With** the Claude worker profile's single-writer scan saying `none`: the confirmation `Attach to claudecode session <uuid> as a
  writer? ...` (`extension/cirak-attach/src/extension.ts:125`), then `claude --resume <uuid>` in the session's directory
  (`extension/cirak-attach/src/core.ts:320-323`).
- **With** another claude holding it: `Another claude process of your user holds this session ...`, take-over text "close the other
  claude ..." (`extension/cirak-attach/src/core.ts:290-295`).
- **Without** the scan (no worker profile): `Cirak could not tell whether another claude holds this session ...`, and no attach
  (`extension/cirak-attach/src/core.ts:297-303`).

Verdict: `____`

### L4. Claude waiting for input in the console

1. In a terminal, run a Claude session that ends its turn with a question, and do not answer it.
2. Open the console's Sessions list and that session's page.

**Expected (UNVERIFIED):**
- the state chip `Waiting for input` (`internal/dashboard/display.go:30`), and the filter offers it (`internal/dashboard/shell.go:50`);
- on the page, a card "Waiting for input" with `The session asked a question and nobody has answered it. Cirak never answers it: answer it
  in the session's own terminal.`, the question text and `Asked <time>` (`internal/dashboard/shell.go:186`);
- "Open in VS Code" on it is watch-only: `This session is waiting for an answer: ...` (`extension/cirak-attach/src/core.ts:144-153`).

Verdict: `____`

### L5. Session detail spacing

Open an OpenCode session's page with terminal commands.

**Expected (UNVERIFIED):**
- The identity section, the jump links and the Timeline/Changes grid are separated by the cards' gap.
- "Terminal commands" is a card of its own, with spaced lines (`internal/dashboard/assets/dashboard.css`, the block between
  `/* #1110` and `/* end #1110 */`; `internal/dashboard/shell.go`, `<section class="card terminal" ...>`).
- The golden is `internal/dashboard/testdata/golden/detail-opencode-full.html`.
- Nothing sits edge to edge.

Verdict: `____`

### L6. `opencode user:` in the doctor

```sh
cirak doctor; echo "exit=$?"
```

**Not in rc.8 while PR #1116 is held.** #1116 waits on maintainer question **DQ5** (from its re-review #1128); it is not a routine
merge before the tag. On `main` (`530ecda`, and still at `5ef9f68`) there is no `opencode user:` line. Only if you decide DQ5 and #1116
is merged before the tag does rc.8 carry it. With #1116 (ADR-038 Q6
(c), slice H1), while the OpenCode server still runs as the Bridge's own user (every install today), the doctor prints:
```
opencode user: the OpenCode server at <url> runs as the Bridge's own user (uid <n>): an injected OpenCode session could read the Bridge's state; ADR-038 Q6 (c) moves it to a separate OS user, see <runbook>
```
then ends `result: warnings (exit 1)` (`cmd/cirak/doctor.go:159`). That exit 1 is expected and stays **until you carry out H1**: the
separate-user runbook `docs/deploy/OPENCODE-SEPARATE-USER.md` of #1116. It is a warning, never a refusal; `cirak status` prints the same
line. (Line texts from #1116 head `ed28c44`, `cmd/cirak/opencodeuser.go:122`, `:157`, `:175`; they may change before the merge.)

**Expected (UNVERIFIED):** if #1116 is not in rc.8, no `opencode user:` line, and the result line is whatever it was on rc.7. If #1116 is
in rc.8, the warning above and `exit=1`.

Verdict: `____`

### L7. Auto-archive is off by default; an unarchive sticks

1. With no `auto_archive_idle_days` in the lifecycle configuration, read the Bridge's start log:
   ```sh
   journalctl --user -u cirak.service --since -10min | grep 'lifecycle:'
   ```
   **Expected (UNVERIFIED):** one of two start lines, both without `auto-archive of idle sessions on`
   (`cmd/cirak/main.go:214`, `cmd/cirak/lifecycle.go:295-310`):
   - with a lifecycle configuration: `lifecycle: registered ... (roots=<n>, overlay=<true|false>)`;
   - without one: `lifecycle: not configured, no lifecycle tools registered (roots=0)` (`cmd/cirak/lifecycle.go:297-298`). That also
     means auto-archive is off.

   The key absent = off (`internal/lifecycle/config.go:416-424`). Do not set it for this check. The line is written once, at the start:
   `--since -10min` finds it only if the last restart (step 1.3) was less than 10 minutes ago. Otherwise widen the window to the time of
   that restart (for example `--since "<time of step 1.3>"`).
2. Unarchive sticking. This is only observable with auto-archive on, and that is a decision for you (DQ6 of #1137). Skip it unless you
   enable it on a test root:
   - archive a test session (`archive_session`), then `unarchive_session` it;
   - leave it unused past the threshold, and wait for the hourly pass.

   **Expected (UNVERIFIED):** the session stays unarchived until it is used again and then idle for the threshold (`docs/CONTRACTS.md:1705-1708`;
   `docs/adr/ADR-036-session-delete.md:571-578`). `unarchived.json` appears beside `overlay.json` with mode `0600`. An archive made by the
   pass has the audit line `trigger: auto_archive_idle` (`internal/mcp/autoarchive.go:23-32`).

Verdict 1: `____`  Verdict 2: `____ (or NOT RUN)`

## 4. Rollback

Reinstall rc.7 the same way, then restart:

```sh
CIRAK_VERIFY=require sh install.sh --version v0.1.0-rc.7
cirak restart
systemctl --user list-units --type=service --all --no-legend 'cirak-console.service' | grep -q . && systemctl --user restart cirak-console.service
cirak version
cirak status
```

- The rc.7 `cirak restart` restarts **only** `cirak.service`. Its `restart` ends at `return s.startScope(ctx, true)`
  (`git show v0.1.0-rc.7:cmd/cirak/service.go`, lines 304-320, the return at line 319). It has no `restartStaleUnits`: `cmd/cirak/staleunits.go` (task #1099)
  is not in `v0.1.0-rc.7`. So `cirak-console.service` would keep running the replaced rc.8 binary. The third line restarts it, and
  only when that unit exists.
- **Confirm:** `cirak version` prints `v0.1.0-rc.7`. rc.7's `cirak status` has no `stale:` lines, so it cannot show a stale console unit.
  `systemctl --user status cirak-console.service` should show it started after the rollback.
- Then remove the extension in code-server if you want to (rc.7 does not use it).
- Not rolled back by this:
  - the code-server workspace trust you granted in 2.3;
  - archives made under rc.8, which stay in the overlay;
  - an `unarchived.json` that rc.8 wrote, which stays in the overlay directory unread. rc.7 has no auto-archive (ADR-036 S3 is not in
    `v0.1.0-rc.7`: no `internal/mcp/autoarchive.go` there) and does not know the file, so it changes nothing under rc.7.

## Known text mismatch (for review, not an operator step)

The extension's watch-only text for a session in state `unknown` says
`run cirak admin release-guard <session> --ticket <ticket>` (`extension/cirak-attach/src/core.ts:164-167`).

The actual usage is `cirak admin release-guard --session opencode:ses_<id>|claudecode:<uuid> --execution <execution_id> --ticket <ticket>`
(`cmd/cirak/admin.go:62`).

Follow the admin usage, not the banner. The banner's shorter shape fails closed: a positional `<session>` or a missing `--session` or
`--execution` is a usage error with exit 2, and nothing is released (`cmd/cirak/admin.go:89-91`). The banner text lives in the pinned
`.vsix`. Changing it is a separate task (review #1147 finding 4), not part of rc.8.
