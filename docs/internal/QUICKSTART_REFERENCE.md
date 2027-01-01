# Cirak quickstart reference: every step in full

> The first steps of a person are the [quickstart](../QUICKSTART.md). This is the full reference it was before, every flag and its source; it moved here unchanged except for its links.

This is the end-user path for Cirak v0.1: install the binary, point it at an OpenCode server you already run, write a
checked configuration with `cirak init`, start it with `cirak start`, connect Claude, have a first conversation, open
the read-only dashboard, and rotate the token with `cirak token rotate` and upgrade safely. `cirak help` lists every
command; a test keeps this guide and that list in step. Every command and flag below is cited to the
code or the accepted ADR; anything that depends on a release channel that is not published yet is marked **after
v0.1.0**.

Cirak is a single Go binary. It never installs or starts OpenCode and never approves a native permission request for
you. It works on existing sessions by default; session creation is an optional operator-enabled lifecycle tool
(ADR-022), never part of the seven-tool core. Keep using OpenCode/Claude Code for the session and its permission
prompts.

The setup commands are designed in [ADR-029](../adr/ADR-029-zero-friction-setup.md). `cirak connect` (its S4 slice) is on
this build: section 5 describes it, and shows the manual connector steps, which stay correct if you use your own public host.

**On Windows, use [Windows (WSL2)](#windows-wsl2)** at the end of this guide: v0.1 has no native Windows binary, so
everything runs inside a WSL2 Linux distribution.

## 1. Install

Until **v0.1.0** there are only release candidates. They install with `install.sh` (§1.1); put the newest tag from the
[releases page](https://github.com/nevzatcirak/cirak/releases) in both places. The other channels below work from v0.1.0 on.

### 1.1 `install.sh` (GitHub Releases)

Download and inspect the released script (the page also shows the `curl | sh` form):

```sh
curl -fsSL https://github.com/nevzatcirak/cirak/releases/download/v0.1.0-rc.26/install.sh -o install.sh
less install.sh
sh install.sh --version v0.1.0-rc.26
```

The script installs `$HOME/.local/bin/cirak` by default, or `/usr/local/bin/cirak` with `--system` (sudo only for
that copy), is idempotent, and is safe to re-run ([install.sh:1-11, 236-260](../../install.sh)). It supports
`--version vX.Y.Z`, `--system`, `--dry-run`, `--from-dir DIR`, and the environment `CIRAK_DOWNLOAD_BASE` (an HTTPS
mirror) and `CIRAK_VERIFY=require` ([install.sh:19-34](../../install.sh)). It never edits a shell profile, unit, drop-in
or config, and never starts a service.

**Verify before running.** The script always checks the archive's sha256 against `checksums.txt`, and checks the
cosign bundle of `checksums.txt` when `cosign` is on the PATH; a mismatch or a failed signature stops it
([install.sh:200-220](../../install.sh)). To verify a downloaded archive yourself, use the release's own block
([`.goreleaser.yaml:161-205`](../../.goreleaser.yaml)):

```sh
sha256sum --ignore-missing -c checksums.txt
cosign verify-blob \
  --bundle checksums.txt.sigstore.json \
  --certificate-identity "https://github.com/nevzatcirak/cirak/.github/workflows/release.yml@refs/tags/v0.1.0-rc.26" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  checksums.txt
gh attestation verify cirak_linux_amd64.tar.gz -R nevzatcirak/cirak   # optional, needs gh
```

For an offline or air-gapped host, `sh install.sh --from-dir DIR` uses the archive, `checksums.txt` and the optional
bundle in that directory and makes no request ([install.sh:176-193](../../install.sh), ADR-026 §4.1).

### 1.2 Homebrew — after v0.1.0

```sh
brew install nevzatcirak/tap/cirak
```

The tap is `nevzatcirak/homebrew-tap`; the formula installs the single binary and its test runs `cirak version`
(ADR-026 §4.2). It is a formula, not a cask; Linuxbrew is included.

### 1.3 npm — after v0.1.0

```sh
npm i -g @nevzatcirak/cirak
```

D33 scopes the wrapper as `@nevzatcirak/cirak` (ADR-026 amendment, §4.3). The npm package is a launcher only: it
starts the platform Go binary with inherited stdio and forwards the exit code and signals; Node is never the backend.
If no platform package is installed it prints the `install.sh` command and exits non-zero — it never downloads
silently (ADR-026 §4.3). The platform packages live under the same `@nevzatcirak` scope.

### 1.4 `.deb` / `.rpm` — after v0.1.0

Download the package asset for your architecture and install it with your package manager (`apt install ./cirak_*.deb`
or `dnf install ./cirak-*.rpm`; the exact asset names are produced by the release). The package ships `/usr/bin/cirak`,
the systemd unit `/usr/lib/systemd/system/cirak.service`, and `/etc/cirak/cirak.env.example`; it **does not enable,
start or restart** the service ([`.goreleaser.yaml:35-75`](../../.goreleaser.yaml), ADR-026 §4.4). The unit runs as
`User=cirak`, `ProtectSystem=strict`, `ProtectHome=true`, `Restart=no` (deliberate: a crash restart would start a new
writer lifetime without the ADR-010 fence) ([packaging/cirak.service:5-23](../../packaging/cirak.service)).

### 1.5 Build from source (works before v0.1.0)

```sh
git clone https://github.com/nevzatcirak/cirak.git
cd cirak
CGO_ENABLED=0 go build -trimpath -buildvcs=true -ldflags='-buildid=' -o cirak ./cmd/cirak
./cirak version
```

`go.mod` requires Go 1.25; the release toolchain is go1.27.2. Build **outside** the clone's `out/`/`GOCACHE`; a
cache inside the tree stamps `vcs.modified=true` (F-H5-5, ADR-026 §3.1).

## 2. Prerequisites: an existing OpenCode server

Cirak is a bridge, not an OpenCode replacement. Start the OpenCode server you already use on loopback, for example:

```sh
opencode serve --hostname 127.0.0.1 --port 4096
```

That is the command used and verified against **OpenCode 1.19.4** in the H1 evidence
([docs/H1_EVIDENCE.md:18-19](../H1_EVIDENCE.md)). Cirak's default `OPENCODE_URL` is
`http://127.0.0.1:4096` ([cmd/cirak/init.go:60-64](../../cmd/cirak/init.go)); point it elsewhere only with a loopback
URL. If the server requires Basic auth, keep `OPENCODE_SERVER_USERNAME`/`OPENCODE_SERVER_PASSWORD_FILE` in a private
environment/file — never a command line.

You also need an **existing** native session (the seven core tools never create one; the optional lifecycle tools
can, but only when you configure a lifecycle root). Without a session list, every session whose live directory is
under a workspace root is usable (ADR-029 A1); `--session <id>` restricts Cirak to the listed IDs. Grant Cirak only the
workspace roots (and session IDs) you trust; discovery can make OpenCode bootstrap a directory's `.opencode` plugins, so an
untrusted root is not safe even in read-only mode (CONTRACTS, "Discovery bootstraps native instances").

One OpenCode server serves every repository under the roots: discovery lists the sessions of every project whose own
worktree is under a root (OpenCode 1.19.4 `GET /project` plus `GET /session?scope=project` with that worktree) and, for
every configured root, the sessions of the project that contains the root. The root's own scoped query resolves the
project for that directory, which covers OpenCode's `global` project (used for a non-git directory, whose upstream
worktree is the literal `/`) and a git project whose top level is above the root (for example `acl.roots=/repo/sub` for
the repository at `/repo`); a project whose worktree is outside every root is not listed. A new repository under the
same root therefore does not need its own server or a `WorkingDirectory` change. The session's own directory still has
to be under a root for every call (ADR-029 A1).

## 3. `cirak init`: write and check the configuration

### 3.1 Interactive local mode (the normal path)

Run as the user that will run Cirak, in the directory you want to work in. The wizard (ADR-029 slice S2) finds an
OpenCode server **owned by you** on loopback (it probes ports 4096 to 4110 without any credential, and never uses a
server owned by another user: pass `--opencode-url` to use one deliberately), takes the **current directory** as the
workspace root (`/` is refused and your home directory needs a typed `yes`), picks the **first free loopback port from
8080**, and asks no session question: the session list is optional (ADR-029 A1), so with no `--session` the config has
no `acl.sessions` and `config check` reports `admission: root`. If OpenCode asks for credentials, `init` reads
`OPENCODE_SERVER_USERNAME` and `OPENCODE_SERVER_PASSWORD_FILE`, else asks for them (the password is hidden), and
**validates them against the server; credentials that are not accepted stop the setup and nothing is written**.
**A credential is sent only to a server whose loopback listener is owned by you, and this holds for an explicit
`--opencode-url` / `OPENCODE_URL` too**: for a server owned by another user, or whose owner this host cannot determine
(for example no `/proc`), `init` sends nothing and tells you to configure the credential manually; the owner is read
again right before each credential is sent. That read and the credential request are **not atomic**: a listener that
changes hands in that window can still receive the credential. A server whose owner cannot be determined is **never
selected automatically**: `init` asks you to type its URL (Enter does not choose it), and with `--yes` it stops. An
OpenCode server is recognised by a real answer (an object from `GET /session/status` and an array from `GET /session`),
not by any `200`. A scheme-less loopback URL such as `127.0.0.1:4097` is accepted as `http://127.0.0.1:4097`. The
lifecycle root is asked only with `--advanced`. Then it checks every root, shows one **summary** that you accept with
Enter (or change one line by typing its name), writes a `0600` config and a token file, and prints the connector values
([cmd/cirak/init.go](../../cmd/cirak/init.go), [cmd/cirak/initdetect.go](../../cmd/cirak/initdetect.go)). A representative
transcript (paths and IDs shortened). The token is **not printed on its own**: on a terminal `init` asks
`Show the token now so you can paste it into Claude? [y/N]` (default no), or prints it once with `--show-token`; `--yes`
never prints it, and on no or no answer it says which file holds it:

```text
$ cd /srv/demo && cirak init
Workspace root [/srv/demo]:
OpenCode: found http://127.0.0.1:4096 (owned by you)
OpenCode: reachable at http://127.0.0.1:4096 (version: unknown)
root /srv/demo: ok (owned by root or you, readable and traversable by you)
Setup summary
  opencode     http://127.0.0.1:4096 (owned by you)
  credentials  none needed
  root         /srv/demo
  sessions     every session under the root (root admission)
  listen       127.0.0.1:8080
  config       /home/you/.config/cirak/config.json
  token        /home/you/.config/cirak/token (new file, expires 2026-12-07T09:00:00Z)
  service      none
Press Enter to accept, or type the name of a line to change (opencode, root, sessions, listen):
wrote /home/you/.config/cirak/config.json (mode 0600)
wrote /home/you/.config/cirak/token (mode 0600)
config check of what was written:
result: clean
Connector values (Claude Chat, custom connector):
  URL:    http://127.0.0.1:8080/mcp
  Header: Authorization: Bearer <token>
Show the token now so you can paste it into Claude? [y/N] y
  Token (shown once, ...): <64-character token>
Next steps:
  1. cirak config check --config /home/you/.config/cirak/config.json
  2. start it: cirak --config /home/you/.config/cirak/config.json
  3. smoke: cirak doctor --config /home/you/.config/cirak/config.json --smoke
```

The root check is the live F-H5-1/F-H5-2 rule: the root must exist, be canonical and owned by `root` or the service
user, and the service user needs `r-x` on it (and read on its `.git`); on failure `init` prints the exact fix and **never applies
it** ([cmd/cirak/init.go](../../cmd/cirak/init.go), ADR-027 §2 item 2): for a service user
`chown root:<group> <root> && chmod 0710 <root> && setfacl -m u:<service-user>:rwx <root>`; for you (operator mode, the
normal path) your own command. A workspace root you type that does not exist yet is created for you after a `[Y/n]`
(one directory, mode `0700`) when its parent is writable by you; otherwise `init` prints
`sudo install -d -o <you> -g <group> -m 0700 <dir>` and asks again. `init` also finds an OpenCode of **yours** on any
loopback port (for example `opencode serve --port 4196`): on Linux from the sockets of your own uid, on macOS from
`lsof -n -P -l -a -iTCP -sTCP:LISTEN -u <your uid>` (the selectors are ANDed and only rows of your numeric uid count); a URL you type that names another address than the listener (`127.0.0.1` against a `::1`-only server, or `localhost`) is not confirmed as yours and gets no credential; a server bound to `::1` only is probed on `::1`, and a server bound to every interface
(`0.0.0.0`) is found only in the range 4096..4110. It never offers another user's server as the default.
An existing config is detected **first**: `init` asks `Replace it (a backup of the old file is kept)? [y/N]` before any
other question (`--yes` without `--force` stops at once), so a summary you accepted is never silently dropped.
`init` configures `writer.admin_socket` for you (`$XDG_RUNTIME_DIR/cirak/admin.sock`, a 0700 directory the user service
creates itself; on macOS and without `XDG_RUNTIME_DIR`, `~/.local/state/cirak/run/admin.sock`), so `stop` and
`token rotate` can see whether an execution is in flight. `start`, `status`, `connect`, `token rotate` and `doctor`
print `no config: run cirak init` when there is no config yet, and exit non-zero; `stop` and `uninstall` still work, so
a service that cirak wrote can be stopped without its config. The exemption of the daemon's own environment is **by
name**: any non-empty `CIRAK_ALLOWED_ROOTS`, `CIRAK_TOKEN_FILE`, `CIRAK_TOKEN` or `CIRAK_TOKEN_CREDENTIAL` (or the
legacy twins) counts as an explicit setup and keeps the commands working as before, even if it is a stale variable of
your shell; an explicit `--config` does too.

For a service user, run init as that user, or pass `--service-user <name>`: when the invoker differs from the service
user, init stages the files in a private directory and prints the `install -d/-o/-g/-m` commands for root instead of
writing files the service would refuse (ADR-027 §2 item 4). It never runs `chown`/`chmod`/`setfacl`.

### 3.3 Reusing the OpenCode credential of an existing unit

When your OpenCode runs as a systemd unit that loads its password with `LoadCredential=`, the path
`%d/<name>` (or `$CREDENTIALS_DIRECTORY/<name>`) exists **only inside the unit**; in your shell it is nothing. Find the
real source file with `systemctl show -p LoadCredential <unit>` (the part after `name:`), make sure **you** can read it
(otherwise copy it to a `0600` file you own; never paste the password into a command line), and give both variables to
the one command that needs them, on **one** line:

```sh
OPENCODE_SERVER_USERNAME=opencode OPENCODE_SERVER_PASSWORD_FILE=/home/you/.config/cirak/opencode-password cirak init
```

Assignments on **separate lines** without `export` (`VAR=value` then `cirak init`) do not reach the child process, so
`init` finds no credential. `init` checks the credential against the server; one that is not accepted stops the setup
and nothing is written.

### 3.2 Non-interactive and remote mode

`--yes` never prompts and requires the non-secret answers as flags; a token is generated only when `--token-file`
names a new file ([cmd/cirak/init.go](../../cmd/cirak/init.go)). Detection stays on and fails closed: two OpenCode
candidates, a server owned by another user, a server that asks for credentials nobody supplied, or credentials the
server refuses each stop it with a non-zero exit and nothing written; your home directory cannot be confirmed without
a terminal:

```sh
cirak init --yes \
  --root /srv/demo \
  --token-file /home/you/.config/cirak/token
```

Remote mode (needed for a claude.ai connector that reaches the service from Anthropic's network) requires TLS
certificate and key, an HTTPS public origin and a named principal; there is no plaintext fallback (ADR-027 §4):

```sh
cirak init --remote \
  --tls-cert /etc/cirak/tls/fullchain.pem \
  --tls-key  /etc/cirak/tls/key.pem \
  --public-origin https://cirak.example.com \
  --principal operator \
  --root /srv/demo
```

It writes `server.tls.cert_file`/`server.tls.key_file`, `server.public_origin` and the principal beside the local
settings, and the printed connector URL is `<public-origin>/mcp` ([cmd/cirak/init.go:396-462, 1062-1066](../../cmd/cirak/init.go)).
The backend stays loopback/private; an operator-owned HTTPS proxy may terminate the client TLS and must forward over
verified TLS (H3 guide). A certificate alone never switches a local setup to remote.

`--install-service` renders a systemd unit or launchd plist and prints the reload/start commands; it never runs
`systemctl`, `launchctl` or `sudo`, and never starts the service (CONTRACTS, "Service install"; ADR-027 §2 item 5).
Use `--no-service` to install none (the default), and `--force` to replace an existing config (a `0600` backup is
made).

## 4. Start Cirak with `cirak start`, and run `doctor`

```sh
cirak start       # installs the user service if it is missing, then starts it
cirak status      # running or not, config path, listen, mode, token expiry, executions in flight
cirak stop        # stops it; the token is revoked at once
cirak restart     # applies the config on disk to the running service: stop (through the in-flight guard), then start
cirak uninstall   # removes the service file Cirak wrote (cirak uninstall --purge also removes its own config, token and state)
```

**After `cirak init --force` (or any edit of the config) a running service still uses the OLD config**: `cirak start` refuses
to pretend otherwise (it says "running with an older config than the file on disk" and names the next command), `cirak status`
prints `applied: yes | no | unknown` and whether the configured listen address answers, and `cirak restart` applies the new
config; it refuses while an execution is in flight (`--force` overrides), exactly like `stop`. `init` prints this step itself
when it replaces a config.

`cirak start` needs no `--config` (the default config path is used). **Every user, root included, has their own Bridge** (D40, ADR-029): as root it prints `running as root: this Bridge is root's own; prefer a normal user for daily use` and uses root's own user manager, else its own system unit `cirak-root.service` (on macOS a LaunchDaemon `com.nevzatcirak.cirak.root`); it never touches a unit it did not write (the live system unit of an install stays as it is). On Linux it writes
`~/.config/systemd/user/cirak.service` (no `User=`, `Restart=no`: a crash restart would start a new writer lifetime
without the ADR-010 fence) and runs `systemctl --user daemon-reload` and `enable --now`; it prints
`loginctl enable-linger $USER` as a hint, never runs it (a system-level setting you make so the service survives
logout). On macOS it writes a LaunchAgent with `KeepAlive` off and runs `launchctl bootstrap`. With no user manager
(WSL2 without systemd, a container) it says so and runs the Bridge in the foreground. Nothing else is run: every
`systemctl --user`/`launchctl` call has a fixed argument list and is printed before it runs.

**The Bridge is down.** `cirak status` and `cirak doctor` say why a stopped Bridge is stopped (a fail-closed firewall unit, a failure, a normal stop), read-only: see docs/runbooks/bridge-down.md.

**The restart guard.** `cirak stop`, `cirak uninstall` and `cirak token rotate --restart` end a Bridge, which loses every
in-memory execution, idempotency and parent record (ADR-010). They therefore ask the running Bridge, over its admin
socket, whether an execution is in flight and **refuse** if one is, or if the answer cannot be obtained, unless you pass
`--force`. A default setup has no `writer.admin_socket`, so the answer is "cannot determine" and these commands need
`--force` until you configure the admin socket (it is the guard failing closed, not a fault); with the Claude Code
adapter enabled the answer is also unknown.

**An execution that ended unresolved with its child gone** (R4-INFLIGHT; for example a Claude run that ended `unknown` with
`IDENTITY_MISMATCH` and whose CLI exited) still counts as in flight, because its session guard is held and only the operator
releases it (ADR-021 D14 Q3): the restart does not do that for you. `cirak status` then prints `unresolved (child exited): N of the
in-flight executions` and the refusal of `stop`/`restart` names the class and prints the exact command, for example
`cirak admin release-guard --session claudecode:<uuid> --execution <execution_id> --ticket TICKET --socket <admin socket>` (run it as the service user;
`TICKET` is a label you choose; `--socket` defaults to `CIRAK_ADMIN_SOCKET`, then `writer.admin_socket` of the configuration, so it can be left out where the shell sees the configuration; when no source gives a socket the command says which ones it tried).
`cirak upgrade --channel rc` takes the **newest published rc** (the release list from the GitHub API, no token, read in small pages of 3 releases, the newest first, at most 10 pages, usually one; if it cannot be read, the error says `cirak upgrade --version vX.Y.Z-rc.N`; the release is then verified exactly like any other, and its signature must name that tag); `--channel stable` (the default) is the latest release. `--if-idle` installs only when nothing is in flight and no guard is held, otherwise it **skips** (exit 0, printed and audited) and never forces or asks. **`cirak autoupdate on [--channel stable|rc]`** (off by default) installs a daily systemd user timer (a launchd agent on macOS) that runs exactly `cirak upgrade --channel <c> --if-idle`; a start that fails its post-start check is rolled back to the previous binary, as for any upgrade. `cirak autoupdate status` and `off` read and remove it. `cirak upgrade` refuses to run as root, or as a user other than the owner of the configured service, unless root passes `--allow-root`: a root run would replace root's own binary and start root's own unit (`--check` and `--dry-run` stay available). The list is a snapshot as of the child's exit; the release re-checks live that the child exited and
its process group is empty. **After a successful release the run no longer counts in flight and is no longer listed**, so the restart
proceeds without `--force`. `--force` still overrides, and then drops the memory-only guard without that check. A child that may still be
alive (a running one, one whose exit is unknown, or one whose process group is not empty) is never listed as exited and keeps the plain
refusal. The ids are validated against their closed forms before they are printed; the admin `status` answer carries the same list,
bounded to ten entries, and so does the client.

`uninstall --purge` removes only files Cirak wrote, checked again right before each removal: the config and the token
only if they look like the files `init` writes, the overlay and lock directories only at `<state>/cirak/overlay` and
`<state>/cirak/writer-locks`, and a lock directory that holds lock files is left alone (ADR-010). It needs a typed `yes`
on a terminal; `--yes` does not confirm it.

Without a user manager, or to run it by hand, foreground:

```sh
cirak --config /home/you/.config/cirak/config.json
# or, equivalently:
cirak serve --config /home/you/.config/cirak/config.json
```

The optional `serve` word and the four flags `--config`, `--listen`, `--read-only`, `--token-file` are documented in
[`cmd/cirak/config.go:39-66`](../../cmd/cirak/config.go); the default listener is `127.0.0.1:8080` and the MCP endpoint is
`/mcp`. In local mode a non-loopback `--listen` is refused; remote mode is chosen by the public origin, principal or
TLS settings, not by `--listen` (ADR-027 §1.2).

As a packaged system service (after v0.1.0):

```sh
# The package ships a template; the unit's EnvironmentFile=- is optional, so a missed copy is silent.
sudo cp /etc/cirak/cirak.env.example /etc/cirak/cirak.env
sudoedit /etc/cirak/cirak.env          # set the roots/sessions/OpenCode URL this host needs
sudo systemctl daemon-reload
sudo systemctl enable --now cirak
```

The token is `/etc/cirak/token` (loaded by the unit's `LoadCredential=`); configure it before the first start.

The packaged unit is `Restart=no` for the ADR-010 reason above; do not add an automatic restart policy silently. The
`init --install-service` path prints the exact `systemctl daemon-reload`/start commands rather than running them
(CONTRACTS, "Service install"). On macOS, `init --install-service` writes the LaunchAgent/LaunchDaemon and prints the
`launchctl` commands.

**Diagnose before and after a restart:**

```sh
cirak config check --config /home/you/.config/cirak/config.json
cirak doctor --config /home/you/.config/cirak/config.json
cirak doctor --config /home/you/.config/cirak/config.json --smoke
```

`config check` is static (no network, no listener) and exits `0` clean, `1` warnings/unverified, `2` refused
([`cmd/cirak/configcheck.go:32-39`](../../cmd/cirak/configcheck.go)). `doctor` is read-only, prints the config path and
sources, the OpenCode reads, sockets, lifecycle/ACL checks and environment names, with no secret values; `--smoke`
performs one `initialize` + `tools/list` against the already-running service ([`cmd/cirak/doctor.go:29-36`](../../cmd/cirak/doctor.go)).
It exits `0`/`1`/`2` and never starts a listener or writes anything.

## 5. Connect Claude

Cirak's local MCP URL (`http://127.0.0.1:8080/mcp`) is for local MCP clients. **claude.ai connects from Anthropic's
infrastructure, not from your browser**, so it needs a public HTTPS URL on port 443 with the authenticated boundary of
remote mode; do not expose the plaintext listener or use a tunnel that skips it (H3 guide; ADR-006).

`cirak connect [--config path] [--show-token] [--tunnel cloudflared [--yes] [--force]]` (ADR-029 S4, section 2 C and D;
`cirak connect --help` is the authority) is the command for this step.

- **Without `--tunnel`** it starts nothing and writes nothing: for a remote-mode config it prints the connector URL
  (`<public origin>/mcp`), the header `Authorization: Bearer <token>` with the token **file** named, and a token line that
  says the token is not shown; for a local config it explains that Claude cannot reach `127.0.0.1` and names your two ways
  (the tunnel below, or your own public host, `docs/deploy/PRIVATE_HTTPS_PREPARATION.md`).
- **The token** is printed only with `--show-token` (refused, and nothing started, when standard output is not a
  terminal), or at the `Show the token now so you can paste it into Claude? [y/N]` prompt, which appears only when both
  standard input and output are terminals (default no). `--yes` never prints it. It is printed at most once per run; run
  `set +o history` first and clear the screen afterwards.
- **`--tunnel cloudflared` is EXPERIMENTAL** (the only accepted tunnel kind; `cloudflared` must be installed and in
  `PATH`). It refuses, before asking anything, when it cannot work (no config file; the config already names its own TLS
  files or a public origin that is not a quick-tunnel address; `server.listen` not loopback; `token.expires` missing,
  passed or more than `min(limits.token_max_lifetime, 168h)` away, which `cirak token rotate` fixes; a short token; no
  `cloudflared`). Then it shows its consent text (a **third party terminates TLS** and sees every request and response,
  the address changes every time the tunnel starts, no uptime guarantee, your token is the only protection) and starts
  nothing unless you answer `y`/`yes` (or pass `--yes`; with no terminal and no `--yes` it refuses). After consent it
  takes the restart guard of section 4 (`--force` overrides it), makes a self-signed loopback-only origin certificate
  (`origin/` next to the config, key `0600`), starts `cloudflared`, reads the `https://<random>.trycloudflare.com`
  address from its output (strict pattern, 90 s limit), writes `server.public_origin`, `server.principal` and `server.tls`
  to the config (a backup is kept; a config that `config check` refuses is restored), restarts the Bridge, prints the
  values, and **stays in the foreground** supervising the tunnel. It never restarts the tunnel: when `cloudflared` ends or
  the address changes it says so and exits 1; Ctrl-C stops the tunnel and exits 0. Either way the address is gone, and the
  connector must be removed and added again.
- **UNVERIFIED:** that Claude accepts a `trycloudflare.com` address and the self-signed origin hop, that the installed
  `cloudflared` honours the flags `cirak` passes (`tunnel --no-autoupdate --url … --origin-ca-pool …`) and keeps the public
  Host header, and `systemd --user`/`launchctl` on real hosts have **not** been run against real services (ADR-029
  section 8); treat the tunnel as a trial, not a production path.

Use the manual steps below with the HTTPS remote-mode URL of section 3.2 when you run your own public host; they stay
correct.

**What you will do again, whatever you use:** the connector's request header cannot be edited in place, so every
**token rotation** (`cirak token rotate`, section 8) and every **change of the public URL** (a new tunnel address) means
removing the connector in claude.ai and adding it again.

1. In claude.ai, open **Settings → Connectors → Add custom connector** (some accounts show **Customize → Connectors**).
2. Name it (for example `Cirak`), set the URL to `https://cirak.example.com/mcp`, and keep **Streamable HTTP**; do not
   add `/sse` or OAuth credentials.
3. Choose **No sign-in** and a required request header **`Authorization`** with the value **`Bearer <token>`**. Request
   headers are a limited-beta feature: if your account does not offer them, **stop** — this implementation has no OAuth
   server and does not claim OAuth support (H3 guide, "Verified official requirements").
4. Enable the connector in a chat via **+ → Connectors**. Restrict its tool permissions and keep **per-call approval**
   on `send_prompt` and `interrupt_execution`; approve or reject OpenCode permission prompts in OpenCode itself. Cirak
   never auto-approves them.
5. After you **upgrade and restart Cirak**, refresh or reconnect the connector in claude.ai so Chat picks up the new tool schemas. The server
   advertises the `send_prompt` `model` and `agent` inputs, with their descriptions, in `tools/list` (pinned by `cmd/cirak/toolslist_test.go`), so a
   Chat that still shows the old `send_prompt` without them is holding a cached schema or talking to an older or unrestarted server.

A 401 means the Bearer prefix/token or its expiry/rotation is wrong; 403 means the exact Host, TLS-to-backend or Origin
check failed; a TLS error means certificate chain/DNS — never disable verification. See the H3 guide for the exact
failure map.

## 6. The first conversation

Ask Claude to work through the core tools explicitly. The base surface is the 12 tools: the seven below, `wait_execution` (a bounded wait of at most 25 s for an execution to finish or need you), plus
`find_sessions`, `list_repositories`, `get_repository` and `get_harness_capabilities`; a lifecycle config adds
`list_catalog`, and the default reject-only relay adds `reply_permission`, so a default daemon lists 13. Set
`CIRAK_PERMISSION_RELAY=off` for the 12 ([`docs/CONTRACTS.md:74-87`](../CONTRACTS.md), `cmd/cirak/relay.go:13-20`,
`cmd/cirak/doctor.go:492-515`). `doctor --smoke` checks the surface the configuration asks for. A safe first run:

1. **Discover:** “List the Cirak sessions and show me the session `opencode:ses_demo0001`.” Claude calls
   `list_sessions` and `get_session`. Confirm the directory is the workspace you intended.
2. **Read history:** “Read the last messages of that session.” Claude calls `read_session_history`; it returns the newest
   5 native messages with `parts=text_only` (texts and tool names/statuses, no tool output); ask for `parts=all` or a larger
   `limit` only when you need them (ADR-034 S3).
3. **Send a prompt:** “Send this harmless prompt to that exact session, with a new idempotency key:
   `Quickstart check: report your cwd and say OK.`” Claude calls `send_prompt` with the `opencode:` session ID and a
   unique 8–128-byte key; it returns an execution ID. Keep that ID.
4. **Poll:** “Poll that execution until it is terminal.” Claude calls `get_execution_status` with the execution ID.
   Wait for `completed`/`failed`/`interrupted`; `running`, `waiting_for_permission` and `unknown` are not success.
5. **Result:** “Read the result of that execution.” `get_execution_result` returns a bounded **summary** by default
   (state, final text, diff statistics, tool-call counts, errors; at most 16 KiB, no transcript). Ask for `view=full` (pages of at most `max_bytes`,
   following `next_cursor` with the same `max_bytes`) only when you need the messages themselves; all of it is untrusted harness output.
6. **Follow-up:** send a second prompt to the **same** session with a **new** idempotency key; ask the agent to recall
   the first prompt's marker and report its cwd. That proves continuity without creating a session.

### The worker-session flow (ADR-030 section 5)

For a fresh worker, use `create_session` under an allowed lifecycle root: it is deliberately bare
(`root`, `subdirectory`, `title`, `idempotency_key`) and rejects a prompt, model, agent, permission,
parent or harness. A Claude Code session **cannot be created** until ADR-021 A1/D41 lands; use an
existing `claudecode:` session (its capabilities block says `session_creation: false` with the reason).

Before the first prompt, call `get_harness_capabilities` for the chosen session and pick one of the
listed models/agents; the response carries each allowed agent's permission summary. The first
`send_prompt` carries that model/agent, goes through the same allowlist and live validation as any
other prompt, and the returned execution and its history carry the **effective** pair. You can
continue the same session with a different listed pair; the change is visible in the execution and in
a fresh capabilities read. The create never bypasses the allowlist or the validation.

**Claude Code sessions: which model a prompt may name (MODEL-PER-AGENT, D225).** Without `harness.claude.models` a prompt (`send_prompt{model}`) may
name one of Claude Code's own aliases: `default` (what runs when none is said: the configured model, or in `single_user` mode the CLI's own default for
the account you are logged in with, with no `--model`), `opus`, `sonnet`, `haiku`. Other aliases the CLI knows
(`best`, `opusplan`, the `[1m]` long-context forms) and full model names need `harness.claude.models`, a list that, when set, stays the rule:
only its entries may be named. `get_harness_capabilities` says which applies (`claudecode.models`, `default_model`, and `models_reason` when no list is set).
The alias list is from Claude Code's model configuration page (https://code.claude.com/docs/en/model-config), as ADR-030 cites it.
An OpenCode model is also only selectable once it is in the allowlist: `cirak init` writes the default model only, and its summary
lets you type `models` to allow all detected models or a list.

**The model of an agent, and the model that ran (MODEL-PER-AGENT-2, #3017).** `create_session{model}` (Claude Code only, the same closed list as a prompt's) and a prompt's `model` make that the agent's model:
the Bridge writes it into the workspace's record (`agent_models`, beside the first requests of #2884) once the request is accepted, never from anything an agent says; a refused model, a replay and a refused prompt
write nothing. A later `send_prompt` without `model` runs with the agent's (its `model_from` says `agent`; a model named in the prompt says `prompt`; neither: absent); a kept model the list no longer allows is
ignored and the prompt runs with the default. What really ran is the stream's own word: `model` of `system/init` and of the main conversation's assistant messages (a subagent's is not the run's), kept as `ran_models`
in the record (the last run that named one). `get_execution_status`/`get_execution_result` show `model` (ASKED) beside `model_ran` and `model_ran_short` ("Opus 5.6", made by a rule from the id, never a list of today's models); `get_session` and
`list_catalog` show `model`, `model_ran`, `model_ran_short` per session and per agent. Unknown is absent: the asked model is never shown as the one that ran. OpenCode executions keep `model` as asked and have no
`model_ran` (the adapter does not read one yet).

If the outcome is unknown (a timeout, a restart, an ambiguous submission), **do not blindly resubmit**. Reconcile from
the native history/terminal first; an unknown result must never be retried with the same or a new key blindly
(ADR-005; CONTRACTS "Uncertainty"). A `waiting_for_permission` execution is waiting on the native permission workflow,
not on Cirak.

## 7. Dashboard (read-only)

The dashboard is **off by default**. Enable the private unix socket (recommended):

```text
CIRAK_DASHBOARD_SOCKET=/run/cirak-dashboard/dash.sock
```

The unit must create `/run/cirak-dashboard` as a `0700` directory owned by the service user (`RuntimeDirectory=` in the
packaged unit does this); a hand-made directory with any other mode stops the start ([docs/deploy/DASHBOARD.md:20-40](../deploy/DASHBOARD.md)).
Restart Cirak. On a workstation, forward the socket over SSH and open `http://127.0.0.1:8765/`:

```sh
ssh -N -L 127.0.0.1:8765:/run/cirak-dashboard/dash.sock <operator>@<cirak-host>
```

The forward stays on your loopback; never bind it to `0.0.0.0` and never expose the dashboard through a public port.
The dashboard has no token because the `0700` socket directory is the fence; it has no write route and cannot send a
prompt, interrupt, or release anything. It serves the session list/detail, native diffs, and the last 1000 audit
entries, with the dark/light theme toggle ([docs/deploy/DASHBOARD.md:1-35, 55-75](../deploy/DASHBOARD.md),
ADR-023). For the TCP form, `CIRAK_DASHBOARD_ADDR=127.0.0.1:8765` is loopback-only and requires a localhost Host.

## 8. Upgrading and token rotation

**Upgrade.** Re-run `install.sh` (the same version is a no-op; another version replaces the binary through a temp file
and an atomic move), or install the new package, then restart the service. `cirak version` is the version source
([install.sh:236-260](../../install.sh)). A restart loses in-memory executions, idempotency and parent-ID records, so
reconcile any open execution first and never reuse an idempotency key from before the restart (ADR-010/ADR-019).

**Going back from rc.23 to an older release.** From v0.1.0-rc.23 the workspace record (`workspaces.json`, in the overlay directory under `workspace.state_dir`) and the project registry
(`projects.json`) carry the limits of workspaces and projects (ADR-022 A2). A binary older than rc.23 reads both files strictly and refuses a file with a field it does not know: **no workspace
can be listed, started or stopped, and a Bridge with projects configured does not start on the registry**, until the files are put back. Nothing is lost. **Before you upgrade to rc.23, copy the two files**
(`cp workspaces.json workspaces.json.rc22`, `cp projects.json projects.json.rc22`); to go back, stop the service, install the older binary, restore the two copies and start it. Workspaces made after the
upgrade and limits set in the console are not in the copies.

**After an upgrade, if the service refuses to start with "group- or other-writable" or "symbolic link":** from v0.1.0-rc.6 the lock,
overlay and console directories are checked as a private path chain (every ancestor, not only the last directory; ADR-032 S1). Run
`cirak doctor`, then `cirak doctor --fix` (it asks before each `chmod go-w`, only for directories you own), or `chmod g-w,o-w <path>`.
A root-owned group-writable ancestor (for example `/usr/local` 2775 on Debian) or a user-owned symlink in the path cannot be fixed this
way: use a path without them. Details: [docs/RELEASE_NOTES.md](../RELEASE_NOTES.md).

**Token rotation: `cirak token rotate`.** The token is a rotation deadline in local mode; remote mode also enforces
expiry at every request. One command does the rotation (ADR-029 D):

```sh
cirak token rotate               # writes the new token and points the config at it; does not restart
cirak token rotate --restart     # also stops and starts the user service, through the restart guard (a stopped service is just started)
cirak token rotate --valid-for 336h   # a deadline other than the default 168h (see below)
```

It writes a fresh 64-character token to a **new** `0600` file next to the current one (`token-<UTC time>`; an existing
file is never overwritten and the old path is never reused), backs up and rewrites the config so that `token.file`
names the new file and `token.expires` is **168 h** from now by default (or `limits.token_max_lifetime` when that is smaller), keeps
every other config key, and **never prints a token**. The old file is not touched: its token stays valid until the Bridge
restarts, and stopping the service revokes it at once. Rotation costs two things, which the command repeats: the new token
takes effect only at the next restart (a restart loses in-memory executions, idempotency and parent-ID records,
ADR-010/ADR-019, so reconcile any open execution first), and the connector must be **removed and added again** in
claude.ai.

**`--valid-for <duration>`** sets another lifetime: a Go duration such as `24h` or `336h`, at least `1m`, and **at most `limits.token_max_lifetime`**, which is itself at most 720h
(the compiled-in ceiling; the default of the limit is 24h and `cirak init` writes 168h). Above the limit the command refuses, writes nothing and names the key to raise:
set `limits.token_max_lifetime` (or `CIRAK_TOKEN_MAX_LIFETIME`) in the config to at least the lifetime you want, then rotate again. Zero, a negative value, anything that is
not a Go duration (`7d` is not one: write `168h`) and more than 720h are refused as a usage error. A token that lives longer than 24h must be at least 43 characters
(`MinLongLivedTokenLength`); a rotated token has 64, whatever the lifetime. A quick tunnel (`cirak connect --tunnel`) accepts a deadline within 168h only, so rotate without
a longer `--valid-for` for it.

The restart is yours to choose: `--restart`, or a yes to the question on a terminal (default no). It goes through the
restart guard of section 4 **before anything is written**, so a refused restart leaves the files as they were; `--force`
overrides the guard. Without a restart, run `cirak stop && cirak start` when no execution is in flight. `cirak doctor`
warns from **5 days** before the deadline, and when it has passed, and points here.

The command refuses, writing nothing, when it cannot rotate safely: without a config file or with a token that comes from a
systemd credential, from a flag or from the environment (editing the file would change nothing), or when the directory of
the old token file is group or world writable. For an **env-only** setup, write a new `0600` token file and update
`CIRAK_TOKEN_FILE` and `CIRAK_TOKEN_EXPIRES` yourself, within `CIRAK_TOKEN_MAX_LIFETIME` (default 24h; ceiling 720h; a
token above 24h must be at least 43 characters; an init-written config uses 168h,
[`cmd/cirak/init.go:59-60`](../../cmd/cirak/init.go)). There is no per-token denylist: prefer a short lifetime.

## 9. Troubleshooting: the live findings

| Symptom / finding | Cause | Fix |
|---|---|---|
| **F-H5-1** `create`/lifecycle refused, root not usable | A lifecycle root was not owned by `root` or the service user | `chown root:<group> <root>` and keep the root canonical; `cirak init`/`doctor` check it ([H5 evidence:56](../evidence/H5_EVIDENCE_2026-11-21.md)) |
| **F-H5-2** `FORBIDDEN` with no reason on create | The service user lacks `r-x` on the root/created directory, or read on `.git` | Apply the `chmod 0710` + `setfacl -m u:<service-user>:rwx` fix that `init` prints; restart and re-check `doctor` ([H5 evidence:57](../evidence/H5_EVIDENCE_2026-11-21.md)) |
| **F-H5-3** `openat overlay.lock: read-only file system` under `ProtectSystem` | The overlay directory was made by hand, not a `StateDirectory=` | Use the packaged unit's `StateDirectory=cirak/overlay` (or add it to the unit); do not point the overlay into `/run` ([H5 evidence:58](../evidence/H5_EVIDENCE_2026-11-21.md)) |
| **F-H5-4** token rotation by hand | A restart loses in-memory state | `cirak token rotate` (section 8) now does the file and config part; restart through the guard, re-add the connector, reconcile active executions first ([H5 evidence:59](../evidence/H5_EVIDENCE_2026-11-21.md)) |
| **F-H5-5** `vcs.modified=true` in a build | `out/` or `GOCACHE` inside the clone | Build with the output and `GOCACHE` outside the tree; use the exact `go build` from §1.5 ([H5 evidence:60](../evidence/H5_EVIDENCE_2026-11-21.md)) |
| **H6-FIX-1** start refused under `ProtectHome`: `config file /home/<user>/.config/cirak/config.json: permission denied` | The per-user config candidate was unreachable, so discovery refused the start | Use a build with **H6-FIX-1** (merged in this tree): the inaccessible per-user candidate is skipped with one log line. Remove any `Environment=XDG_CONFIG_HOME=/nonexistent` workaround ([ADR-027 §1.2 "As built"](../adr/ADR-027-config-file-and-init.md), [CONFIG_MIGRATION](../deploy/CONFIG_MIGRATION.md)) |
| **H6-FIX-2** `doctor --from-unit` reports false `REFUSED`/`not running` on a healthy unit | Builds before `fd5214d` compared the unit's files and credentials with the doctor process uid, did not resolve `LoadCredential`, and did not probe the active unit | **Fixed from `fd5214d`** (PR #601, H6-FIX-2): checks are made as the unit's `User=`/`Group=` (`stat` only), a system unit without `User=` is root, an unresolvable account is `REFUSED`, `LoadCredential` sources are checked and reported "via LoadCredential", and an active unit is never "not running" ([CONTRACTS "As the unit's user"](../CONTRACTS.md)). Known #601 limitation: a numeric `User=`/`Group=` is currently refused as unresolvable; the live `systemctl show` formats are UNVERIFIED. On an older build, treat those lines as `UNVERIFIED` and check the journal/native service. |

Other common failures: `401` — wrong Bearer prefix, token, expiry or rotation; `403` — exact Host, TLS-to-backend or
Origin; `SESSION_BUSY` — another prompt is active in that native session, wait/poll; `waiting_for_permission` — approve
in OpenCode/Claude Code, not in Cirak; `config check` exit 2 — read the exact refusal (mode/owner/root/ACL) and run the
printed fix; dashboard `503` — the data source failed, retry, and check `doctor`.

## Windows (WSL2)

v0.1 has **no native Windows binary** (D29 Q5; D36). Windows users run the Linux build inside **WSL2**, with
OpenCode, Cirak and the workspace on the Linux filesystem. Native Windows support is planned (ADR-028; not part of
this tree at this base). The WSL-specific commands below were checked against the official Microsoft and OpenCode
documentation on 2026-11-29, but were not executed on a Windows host for this change: treat the WSL behaviour as
**UNVERIFIED** and the Linux commands as the same ones the rest of this guide verifies.

### Install WSL2 and a distribution

In an **administrator** PowerShell (Windows 10 2004+/Windows 11):

```powershell
wsl --install
```

This enables WSL2 and installs Ubuntu by default; `wsl --install -d <Distro>` selects another distribution and
`wsl --list --online` lists them. Restart when asked, then create the Linux user and password when the distribution
first starts. Confirm the version:

```powershell
wsl --list --verbose        # VERSION must be 2
wsl --set-default-version 2 # for newly installed distributions
```

Everything below runs **inside the WSL terminal**, not in PowerShell (except where a `wsl.exe` command is shown).
Source: [Install WSL](https://learn.microsoft.com/windows/wsl/install).

### Install OpenCode inside WSL (pin 1.19.4)

Cirak v0.1 is verified against **OpenCode 1.19.4** only ([ADR-017](../adr/ADR-017-native-stall-liveness.md); §2). The
OpenCode project now defaults to OpenCode 2 (`https://opencode.ai/v2/install`, `@opencode/cli`); do not install that
for Cirak. Use the OpenCode 1 installer and pin the version:

```sh
curl -fsSL https://opencode.ai/install | bash -s -- --version 1.19.4
export PATH="$HOME/.opencode/bin:$PATH"
opencode --version            # must print 1.19.4
opencode serve --hostname 127.0.0.1 --port 4096
```

The installer served at `/install` is the OpenCode 1 installer: it refuses 2.x and accepts `--version` (checked
against the served script on 2026-11-29). It installs `$HOME/.opencode/bin/opencode` and normally appends that
directory to your shell profile; the `export` above covers the current shell, and `--no-modify-path` suppresses the
profile edit if you prefer to manage `PATH` yourself. If you prefer npm, the
OpenCode 1 package still exists (`npm install -g opencode-ai@1.19.4`), but the installer is the path this guide uses.
OpenCode must listen on **loopback inside WSL**, because Cirak's OpenCode URL is a loopback URL (§2). Do not point
Cirak at a Windows-side OpenCode binary.

### Install Cirak inside WSL

After the v0.1.0 release exists (the channels are release assets; before then build from source):

```sh
curl -fsSL https://github.com/nevzatcirak/cirak/releases/download/v0.1.0-rc.26/install.sh -o install.sh
less install.sh
sh install.sh --version v0.1.0-rc.26   # $HOME/.local/bin/cirak; "sh install.sh --system" uses /usr/local/bin and sudo
export PATH="$HOME/.local/bin:$PATH"   # if the installer says the directory is not on PATH
cirak version
```

`install.sh` supports linux/amd64 and linux/arm64 (the WSL2 architectures), always verifies the archive's sha256
against `checksums.txt`, and verifies the cosign bundle when `cosign` is present (`install.sh:34,102-117,195-226`).
It installs one binary and never edits a unit or config.

**Homebrew and npm (after v0.1.0, like the rest of this section).** Inside WSL2 the Linux builds of both channels are
the same as on any Linux host, so §1.2 and §1.3 apply there unchanged: `brew install nevzatcirak/tap/cirak` (needs
Linuxbrew inside WSL) and `npm i -g @nevzatcirak/cirak` (needs Node inside WSL; the launcher picks the `linux-x64` or
`linux-arm64` package). Run them in the WSL terminal, not in PowerShell: a Windows-side npm or Homebrew would not
install the Linux binary. They were not run inside WSL for this change (UNVERIFIED), and `install.sh` stays the path
this guide uses.

The `.deb` (also published with v0.1.0) works inside WSL, and is the path to the packaged systemd unit:

```sh
sudo apt install ./cirak_*_amd64.deb   # replace amd64 with arm64 on an ARM Windows host
```

The package creates the `cirak` system user, installs `/usr/bin/cirak`, `/usr/lib/systemd/system/cirak.service` and
`/etc/cirak/cirak.env.example`, and **does not enable or start** the service
([packaging/cirak.service](../../packaging/cirak.service), [`.goreleaser.yaml:35-75`](../../.goreleaser.yaml)). The unit
runs as `User=cirak` with `ProtectHome=true`, so it reads the system-wide `/etc/cirak` configuration, not your
`~/.config/cirak/config.json`; see the service subsection below.

Before v0.1.0, build from source inside WSL (Go **1.25+**; Ubuntu's package may be older):

```sh
git clone https://github.com/nevzatcirak/cirak.git
cd cirak
mkdir -p "$HOME/.local/bin"
CGO_ENABLED=0 go build -trimpath -buildvcs=true -ldflags='-buildid=' -o "$HOME/.local/bin/cirak" ./cmd/cirak
"$HOME/.local/bin/cirak" version
```

### `cirak init` and the first run

Use the normal local path from §3 and §4, with the workspace roots on the Linux filesystem:

```sh
mkdir -p "$HOME/src/demo"               # ext4 inside the WSL VHD, never /mnt/c (see the limits below)
cirak init                              # detects OpenCode, takes the current directory as the root
cirak config check
cirak serve                             # foreground; Ctrl-C stops it
```

An existing OpenCode session is still required (§2). A root under `$HOME` (or `/srv` on the Linux filesystem) is
owned by you, canonical and readable, which is what `cirak init` checks. Do not use a `/mnt/c/...` path for a
lifecycle root.

### systemd inside WSL2 (optional)

systemd is available only on WSL2 and needs **WSL 0.67.6+** (`wsl --version`; `wsl --update` if the option is
missing); the `[boot]` section is Windows 11/Server 2022. In the WSL terminal:

```sh
sudo nano /etc/wsl.conf
```

Add, keeping any existing sections:

```ini
[boot]
systemd=true
```

Then, from PowerShell, restart the distribution and verify:

```powershell
wsl.exe --shutdown
```

```sh
systemctl status               # systemd is PID 1
systemctl list-unit-files --type=service | grep cirak
```

Sources: [Use systemd with WSL](https://learn.microsoft.com/windows/wsl/systemd) and
[Advanced settings](https://learn.microsoft.com/windows/wsl/wsl-config).

The `.deb` unit is a **system** unit: it runs as `cirak`, loads the token from `/etc/cirak/token` through
`LoadCredential=`, reads `/etc/cirak/cirak.env`, and is `Restart=no` (ADR-010). Configure the service user's files
(the §4 package steps; `cirak init --service-user cirak` prints the root-run `install -o/-g` commands rather than
applying them, ADR-027 §2 item 4), then:

```sh
sudo cp /etc/cirak/cirak.env.example /etc/cirak/cirak.env
sudoedit /etc/cirak/cirak.env
sudo systemctl daemon-reload
sudo systemctl enable --now cirak
```

For a workstation, the simpler path is **`cirak serve` in a WSL terminal** (or `cirak init --install-service
--service-user cirak` to render a unit and print the root commands). Microsoft documents that **systemd services do
not keep the WSL instance alive**: when the distribution shuts down, the service stops too. Use systemd only while
the distribution is running, or keep a WSL session alive; do not treat WSL as an always-on server without a
Windows-side keepalive.

### Reach the dashboard from Windows

The dashboard is off by default and read-only; enable one transport ([deploy/DASHBOARD.md](../deploy/DASHBOARD.md)). For the unix
socket, the parent directory must be owned by the service user with mode exactly `0700`
([`internal/dashboard/listen_linux.go:35-55`](../../internal/dashboard/listen_linux.go)); the packaged unit's
`RuntimeDirectory=cirak-dashboard` already creates it with that mode (set
`CIRAK_DASHBOARD_SOCKET=/run/cirak-dashboard/dash.sock` in `/etc/cirak/cirak.env` to enable the listener). `/run`
is recreated when WSL restarts, so for the foreground path create the directory before each start:

```sh
sudo install -d -m 0700 -o "$(id -un)" -g "$(id -gn)" /run/cirak-dashboard
CIRAK_DASHBOARD_SOCKET=/run/cirak-dashboard/dash.sock cirak serve
```

Inside WSL you can read it without a browser or token:

```sh
curl --unix-socket /run/cirak-dashboard/dash.sock http://localhost/
```

For a Windows browser, keep the listener on loopback and bridge the socket to a loopback TCP port in WSL:

```sh
sudo apt install -y socat
socat TCP-LISTEN:8765,bind=127.0.0.1,fork UNIX-CONNECT:/run/cirak-dashboard/dash.sock
```

Then open `http://localhost:8765/` in Windows. WSL2 forwards loopback TCP to Windows by default
(`localhostForwarding=true`). If you disabled forwarding, use the SSH forward below instead of exposing the port;
never bind the forward to `0.0.0.0`. The alternative TCP transport is also loopback-only:
`CIRAK_DASHBOARD_ADDR=127.0.0.1:8765` (Host must be `localhost`, `127.0.0.1` or `[::1]`). The unix socket refuses
any request with an `Origin` header, so open it as a top-level page; the TCP form rejects a foreign `Origin` too.
If you prefer SSH from Windows and run `sshd` in WSL, forward the socket instead (OpenSSH 6.7+):

```powershell
ssh -N -L 127.0.0.1:8765:/run/cirak-dashboard/dash.sock <you>@localhost
```

The dashboard has no token; the `0700` socket directory (or the loopback TCP listener) is the fence. Keep it on
loopback and never expose it through a public port or a Windows firewall rule.

### Remote mode behind a reverse proxy

Remote mode is the same as on Linux: TLS certificate and key, an HTTPS public origin and a named principal (ADR-027
§4), for example through `cirak init --remote` (§3.2). Cirak keeps its own listener loopback/private and validates
the exact public `Host`; the proxy terminates the client TLS and forwards **only `/mcp`** over verified TLS,
preserving the public Host and never disabling certificate verification. Start from
[`docs/deploy/Caddyfile.example`](../deploy/Caddyfile.example) and the [H3 connector guide](../H3_CONNECTOR_GUIDE.md); the
Traefik notes are in [`docs/deploy/TRAEFIK_PRIVATE_BACKEND.md`](../deploy/TRAEFIK_PRIVATE_BACKEND.md). Never proxy
OpenCode's port 4096, and never use a tunnel that bypasses the authenticated remote boundary. On WSL, run the proxy
inside the distribution or on Windows and forward to the Cirak listener; the Windows/WSL port-forwarding step is
outside this guide and **UNVERIFIED** here.

### Known limits on WSL2

- **No native Windows binary.** Do not run a Windows build of Cirak; there is none in v0.1. ADR-028 is the planned
  native port.
- **`/mnt/c` is DrvFs, not a POSIX filesystem.** Without metadata (the default), WSL maps the Windows user's
  effective access to the `user`/`group`/`other` bits and sets every file's UID/GID to your WSL user; `chmod` has
  almost no effect and ownership is not real. With metadata enabled, stored mode bits are still constrained by the
  Windows ACL, and the metadata is not enabled by default
  ([File permissions for WSL](https://learn.microsoft.com/windows/wsl/file-permissions)). Cirak's root checks
  (canonical path, owner `root` or the service user, `r-x` bits, readable `.git` —
  [`cmd/cirak/init.go:582-608`](../../cmd/cirak/init.go)) and the lifecycle root owner check
  ([`internal/lifecycle/config.go:319-345`](../../internal/lifecycle/config.go)) cannot be a security boundary there.
  **Never use a `/mnt/c` path as a lifecycle root** (or as a workspace root); keep workspaces on the ext4 VHD under
  `$HOME` or `/srv`. The same applies to the dashboard's `0700` socket directory.
- **systemd does not keep WSL alive.** A Cirak unit stops when the distribution shuts down; the terminal
  `cirak serve` path has the same lifetime. For an always-on deployment use a Linux host, not WSL.
- **Windows-side edits.** Files reached through `\\wsl$` use your WSL user's permissions; editing them from Windows
  tools can change modes and `.git` contents. Keep Git operations inside WSL.
- The WSL2-specific steps (localhost forwarding, the socat/SSH bridge, and systemd under a Windows host) were not
  exercised on a Windows host for this change and are marked **UNVERIFIED**; the Linux steps are the same ones
  verified elsewhere in this guide.

## Sources

Every command/flag above is from the cited code: `install.sh`; `cmd/cirak/init.go` (flags 36-48, remote 396-462,
root checks 560-573, connector 1062-1076); `cmd/cirak/config.go` (serve flags 39-66); `cmd/cirak/configcheck.go`
(32-39); `cmd/cirak/doctor.go` (29-36); `packaging/cirak.service`; `.goreleaser.yaml`; `docs/CONTRACTS.md`;
`docs/adr/ADR-026`, `ADR-027`; `docs/deploy/CONFIG_MIGRATION.md`, `docs/deploy/DASHBOARD.md`; `docs/H1_EVIDENCE.md`;
`docs/H3_CONNECTOR_GUIDE.md`; `docs/evidence/H5_EVIDENCE_2026-11-21.md`. H6-FIX-2 is part of this tree from
`fd5214d` (PR #601).

The Windows section additionally uses Microsoft's [Install WSL](https://learn.microsoft.com/windows/wsl/install),
[Use systemd with WSL](https://learn.microsoft.com/windows/wsl/systemd),
[Advanced settings](https://learn.microsoft.com/windows/wsl/wsl-config) and
[File permissions for WSL](https://learn.microsoft.com/windows/wsl/file-permissions), and the OpenCode 1 installer
served at <https://opencode.ai/install> (version pinning and the 2.x refusal were read from the script on
2026-11-29; the OpenCode documentation currently defaults to the 2.x `/v2/install`). The platform decision is
ADR-026 §1.2/D29 Q5 and D36; ADR-028 is the planned native-Windows port and is not in this tree at this base.
