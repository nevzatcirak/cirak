# Cirak

Cirak is a local-first MCP bridge that lets Claude Chat supervise coding-agent sessions you already run. It connects
Claude to an existing OpenCode server (the Claude Code adapter is off by default and experimental), exposes a small
set of tools to discover and read sessions, send a prompt, follow the execution, read its result and interrupt it,
and never starts OpenCode. It works on existing sessions by default; session creation exists only as an optional
operator-enabled lifecycle tool (ADR-022). The session, its workspace and its permission decisions stay yours. **Status: v0.1, single maintainer; the first public tag is `v0.1.0`.**

## What you get

- **A small MCP surface** — the 11 base tools: the seven core tools `list_sessions`, `get_session`,
  `read_session_history`, `send_prompt`, `get_execution_status`, `get_execution_result`, `interrupt_execution`, plus
  `find_sessions`, `list_repositories`, `get_repository` and `get_harness_capabilities`. A lifecycle config adds
  `list_catalog`; the default reject-only relay adds `reply_permission` (12 tools), and
  `CIRAK_PERMISSION_RELAY=off` leaves the 11 ([CONTRACTS](docs/CONTRACTS.md#h2-implemented-mcp-contract-v02)).
- **Existing sessions by default** — the native session, cwd, history and permission prompts are OpenCode's. Session
  creation is not on the default surface; the optional lifecycle tools can create one only when an operator
  configures a lifecycle root (ADR-022).
- **Fail-closed submissions** — a unique idempotency key per prompt, an explicit execution ID, and no automatic retry
  of an unknown outcome; reconcile from native history instead ([ADR-005](docs/ARCHITECTURE.md)).
- **One writer per native session** — a shared filesystem lock and guard keep cooperating writers apart
  ([ADR-010](docs/adr/ADR-010-single-writer.md)).
- **Read-only dashboard** — sessions, diffs and the audit ring over a private unix socket, with a dark/light toggle
  ([DASHBOARD](docs/deploy/DASHBOARD.md)); behind a sign-in on a private host it is the remote operator console with a session timeline
  and an "Open in VS Code" link ([CONSOLE](docs/deploy/CONSOLE.md), ADR-031).
- **Report-only liveness** — stalled, retrying, tool-running and provider-error badges; no state change, no
  auto-approval ([ADR-017](docs/adr/ADR-017-native-stall-liveness.md)).
- **Configuration you can check** — `cirak init` writes a strict `0600` JSON file, `cirak config check` validates it,
  and `cirak doctor` is the read-only diagnosis to paste into a bug report ([ADR-027](docs/adr/ADR-027-config-file-and-init.md)).
- **Packaging and service files** — a binary, a systemd unit or launchd plist from `init`, and `.deb`/`.rpm` packages
  after v0.1.0 ([ADR-026](docs/adr/ADR-026-cirak-name-and-distribution.md)).

## Security model

Cirak is a harness, not an autonomous supervisor. By default it listens on loopback, requires a bearer token, and
authorizes only the workspace roots and native session IDs you name. The dashboard is read-only and has no token: it
uses a `0700` unix socket or a loopback-only TCP listener, reached through an SSH forward. Remote mode (for Claude
Chat, which connects from Anthropic's infrastructure, not from your browser) requires TLS, an HTTPS public origin and
a named principal; a reverse proxy may terminate the client TLS and forward over verified TLS. There is no OAuth
server and no token passthrough — a fixed `Authorization: Bearer` header is the supported connector credential
([H3 guide](docs/H3_CONNECTOR_GUIDE.md)). Liveness is report-only. Cirak never auto-approves a native permission
request: approve or reject prompts in OpenCode/Claude Code, and keep per-call approval on `send_prompt` and
`interrupt_execution` in Claude. The reject-only relay (when enabled) can decline a request, but it never allows one. One token represents one operator with one immutable ACL; sharing it is unsupported.

## Status and support

Cirak is a v0.1 project maintained by one person, with **no SLA** and best-effort security response. Supported: the
latest minor of the latest release, linux/amd64 and linux/arm64, with OpenCode **1.19.4** (the version pinned by
ADR-017). The Claude Code adapter is off by default and experimental. The repository's public remote Claude Chat
acceptance is not recorded yet — see [H3 evidence](docs/H3_EVIDENCE.md); local MCP and the deterministic local
checks are what this repository exercises. The legacy `BRIDGE_*` names are accepted until v0.2.0 with one warning
per variable; a `CIRAK_X` and `BRIDGE_X` with different values refuse the start
([ADR-026 §2.3](docs/adr/ADR-026-cirak-name-and-distribution.md)). Report vulnerabilities through GitHub private
vulnerability reporting, never a public issue ([SECURITY](SECURITY.md)).

| Platform | Status in v0.1 |
| --- | --- |
| linux/amd64, linux/arm64 | Supported (the release targets) |
| macOS (darwin/amd64, darwin/arm64) | Experimental; core features only, runtime unverified |
| Windows via WSL2 | Run the linux/amd64 or linux/arm64 build inside WSL2; see [Windows (WSL2)](docs/QUICKSTART.md#windows-wsl2) |
| Native Windows | Planned (ADR-028); no native Windows binary in v0.1 |

There is no native Windows binary in v0.1 (D29 Q5, D36): Windows users run the Linux build inside WSL2, with
OpenCode and the workspace on the Linux filesystem. The [Windows (WSL2) quickstart](docs/QUICKSTART.md#windows-wsl2)
covers WSL installation, the pinned OpenCode 1.19.4 install, Cirak install, systemd, the dashboard and the
`/mnt/c` limits.

## Install and first run

Follow **[docs/QUICKSTART.md](docs/QUICKSTART.md)** for the end-to-end path: install → OpenCode → `cirak init` →
serve/`doctor` → connect Claude → first conversation → dashboard → upgrade/token rotation → troubleshooting. The
release channels (`install.sh`, Homebrew, npm, `.deb`/`.rpm`) are published **after v0.1.0**; until then build from a
checkout:

```sh
git clone https://github.com/nevzatcirak/cirak.git
cd cirak
CGO_ENABLED=0 go build -trimpath -buildvcs=true -ldflags='-buildid=' -o cirak ./cmd/cirak
./cirak version
```

Once v0.1.0 is published (a maintainer step), the channels are, besides `install.sh`
(`curl -fsSL https://github.com/nevzatcirak/cirak/releases/latest/download/install.sh -o install.sh`, inspect it, then `sh install.sh`):

```sh
brew install nevzatcirak/tap/cirak            # Homebrew formula (Linux and macOS)
npx @nevzatcirak/cirak version                # npm launcher; npm i -g @nevzatcirak/cirak installs the cirak command
```

Both verify what they install: the formula pins the sha256 of each release archive, and the npm packages carry the
binaries (no install script, no download at run time) with their sha256 pinned in the launcher package, published
with npm provenance. See [docs/deploy/CHANNELS_RUNBOOK.md](docs/deploy/CHANNELS_RUNBOOK.md).

Go 1.25 or newer is required (`go.mod`); the release toolchain is go1.27.2. Do not put an `out/` directory or
`GOCACHE` inside the clone when you build: that stamps `vcs.modified=true` (F-H5-5, [H5 evidence](docs/evidence/H5_EVIDENCE_2026-11-21.md)).

## Renaming and compatibility

> **Harness Bridge is now Cirak** (ADR-026, decisions D26 and D29). The binary is `cirak`, the Go module path
> `github.com/nevzatcirak/cirak`, the MCP server name `cirak`, and every Cirak environment variable `CIRAK_*` (`OPENCODE_*` and `CREDENTIALS_DIRECTORY` keep their names, ADR-026 section 2.1). The old
> `BRIDGE_*` names are still read until v0.2.0: each one prints one warning at startup (never a value); if a
> `CIRAK_X` and its `BRIDGE_X` twin are both set to different values the daemon refuses to start and names both
> variables; an empty value counts as unset on both sides. The tool contract, the audit field names, the
> `harness-bridge-agent` / `harness-bridge-planner` protocol markers and host-side names are unchanged. The GitHub
> repository was renamed to `nevzatcirak/cirak` on 2026-11-29 (the old URL redirects).


**Configuration file (ADR-027 S1).** Every setting below can also live in one JSON file
(`/etc/cirak/config.json`, `$XDG_CONFIG_HOME/cirak/config.json`, `--config path` or `CIRAK_CONFIG`; never a file
in the current directory). The order is flag, environment, file, default; a setting that is in both the
environment and the file with different values stops the start (it names the key, never a value). The file is
mode `0600`, holds no secret (only a token file or a systemd credential name), and is checked before a restart
with `cirak config check` (exit 0 clean, 1 warnings, 2 refused). With no file nothing changes. See
[CONTRACTS](docs/CONTRACTS.md#configuration-file-adr-027-s1) and [ADR-027](docs/adr/ADR-027-config-file-and-init.md).

`cirak init` (ADR-027 S2) writes that file for local mode: it probes OpenCode, checks the workspace roots, generates a
64-character token (shown once, on a terminal only), writes a `0600` config, and prints the connector values. It never
applies `chown`, `chmod` or `setfacl`, and `cirak init --yes --root /path --session ses_... --token-file /path/token` is the
non-interactive form. `--install-service` also renders a systemd unit (or a launchd plist) and prints the install and
reload commands; init never starts it. See [CONTRACTS](docs/CONTRACTS.md#cirak-init-adr-027-s2).

`cirak doctor` (ADR-027 S3) is the read-only diagnosis to paste into a bug report: the config and where each setting
comes from, the live OpenCode reads, the sockets, the lifecycle and ACL files, and the environment names, with no
secret. `--from-unit <name>` reads a systemd unit's environment instead of your shell, and `--smoke` makes one
`initialize` + `tools/list` call against the running service. See [CONTRACTS](docs/CONTRACTS.md#cirak-doctor-adr-027-s3).

`cirak config import --from-unit <name> --out /etc/cirak/config.json` (ADR-027 S4) turns a running unit's environment
into the config file, value-free in every output, and `cirak init --remote` sets up remote mode (TLS certificate and key, an
HTTPS public origin, a named principal). The step-by-step migration of an existing host, with its rollback, is in
[CONFIG_MIGRATION](docs/deploy/CONFIG_MIGRATION.md); it is an operator procedure, never run by the tools.

`CIRAK_ALLOWED_ROOTS` is an OS path-list (`:` on Ubuntu) and is required.
`CIRAK_ALLOWED_SESSIONS` is a comma-separated list of native IDs and is **optional** (ADR-029 A1): with it, a session is
usable only if it is listed **and** its live directory is under a root (the explicit list, unchanged); **without it**
(the config key `acl.sessions` absent, or the variable unset or empty), a session is usable when its live directory is
under a root, decided on every call. A present but empty `acl.sessions: []` is refused by `config check`. Claude Code
sessions are always admitted by the explicit list alone. The single bearer token represents the local principal with
that ACL. The roots, and a list if you use one, must name only sessions in workspaces whose `.opencode` content
(up to the worktree root) the operator trusts: read-only discovery can make
OpenCode bootstrap those directories and execute their plugins, also with
`CIRAK_READ_ONLY=1` (CONTRACTS.md, "Discovery bootstraps native instances").
`OPENCODE_SERVER_USERNAME` defaults to `opencode`. Listener defaults to
`127.0.0.1:8080`, endpoint `/mcp`; `CIRAK_LISTEN` must remain loopback.
Keep tokens in the environment; do not commit them or enable shell tracing.

Tools: `list_sessions`, `get_session`, `read_session_history`, `send_prompt`,
`get_execution_status`, `get_execution_result`, `interrupt_execution`. Use
`opencode:<native-id>` in `session_id` and a unique 8–128 byte idempotency key.
Poll the returned execution ID. An unknown result must not be blindly retried.

Validation:

```sh
gofmt -w cmd internal
go build ./...
go test ./...
go vet ./...
go test -race ./...
```

The deterministic local integration tests use the official SDK client over HTTP
and a native OpenCode API fixture (no provider or credentials required):

```sh
go test ./internal/mcp -run TestSDK -count=1 -v
```

For an explicitly authorized live test, select the existing seeded session and
supply its server credential securely. This command starts only an ephemeral
loopback bridge, connects the official SDK client, and sends two harmless marker
prompts to the existing OpenCode session. It never starts OpenCode or creates a
native session. It validates schemas/discovery, continuity, correlation, cwd,
retained history and duplicate suppression; it does not abort live work.

```sh
export OPENCODE_URL=http://127.0.0.1:4096
export H2_SESSION_ID=ses_REPLACE_WITH_EXISTING_NATIVE_ID
export H2_DIRECTORY=/absolute/existing/session/directory
go run ./cmd/mcpsmoke
```

To exercise the separately running bridge started above, pass its loopback URL
and the same securely supplied `CIRAK_TOKEN`. Omit `H2_MCP_URL` to use the
embedded ephemeral bridge. Optional idle verification waits 65 seconds without
MCP requests, checks expiration of the one-minute transport session, reconnects
with the official SDK, and verifies history and completed executions remain.
It submits no additional prompts after reconnecting.

```sh
export H2_MCP_URL=http://127.0.0.1:8080/mcp
export H2_TEST_IDLE_EXPIRY=1
go run ./cmd/mcpsmoke
```

See [H2 evidence, exact commands and limits](docs/H2_EVIDENCE.md) and
[H1 evidence and reproducible two-turn smoke test](docs/H1_EVIDENCE.md) for
verified API details, successful live two-turn evidence, and operational limitations.
State and idempotency records are in memory; use one bridge instance with
exclusive ownership of selected sessions. Do not expose this privileged service
through a public listener or tunnel.

H3 authenticated HTTPS configuration, current Claude authentication availability,
operator publication steps and the pending ordinary Claude Chat acceptance test
are documented in [H3 connector guide](docs/H3_CONNECTOR_GUIDE.md) and
[H3 evidence](docs/H3_EVIDENCE.md). No public endpoint was deployed.

Writer ownership and restart/migration requirements: [ADR-010](docs/adr/ADR-010-single-writer.md).
Updated writers fail startup without protected shared ownership configuration;
existing installed services are not upgraded automatically.

H4-A development: [audit and exact capabilities](docs/H4_A_EVIDENCE.md),
[repository registry ADR](docs/adr/ADR-012-repository-aware-session-registry.md),
[native delegation ADR](docs/adr/ADR-013-native-subagent-delegation-guidance.md),
and [future provisioning plan](docs/H4_PROVISIONING_PLAN.md). Four additive
read-only discovery tools; no deployment, session creation or process launch.

H4-A [security/discovery review fixes and read-only acceptance procedure](docs/H4_A_REVIEW_FIXES.md) supersede the original Git subprocess metadata reader.

H4-B security continuation: [evidence and acceptance gates](docs/H4_B_SECURITY_EVIDENCE.md),
[ADR-014](docs/adr/ADR-014-workspace-evidence-and-admission.md), and
[opt-in synthetic Linux confinement tests](tests/confinement/README.md).
No production deployment or native session provisioning is included.
