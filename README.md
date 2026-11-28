# Cirak

> **Harness Bridge is now Cirak** (ADR-026, decisions D26 and D29). The binary is `cirak`, the Go module path
> `github.com/nevzatcirak/cirak`, the MCP server name `cirak`, and every Cirak environment variable `CIRAK_*` (`OPENCODE_*` and `CREDENTIALS_DIRECTORY` keep their names, ADR-026 section 2.1). The old
> `BRIDGE_*` names are still read until v0.2.0: each one prints one warning at startup (never a value); if a
> `CIRAK_X` and its `BRIDGE_X` twin are both set to different values the daemon refuses to start and names both
> variables; an empty value counts as unset on both sides. The tool contract, the audit field names, the
> `harness-bridge-agent` / `harness-bridge-planner` protocol markers and host-side names are unchanged. The GitHub
> repository keeps its current name until the maintainer renames it.

Go bridge for continuing **existing** OpenCode sessions. Uses the official MCP Go SDK v1.8.0 with authenticated
Streamable HTTP on loopback (MCP 2025-11-25). Remote Claude Chat integration is a
later phase and has not been tested.

On Ubuntu 24.04 ARM64, install Go 1.25 or newer (verified with Go 1.27.2 linux/arm64), clone
this repository, and use an already running OpenCode HTTP server. Cirak
never starts OpenCode or creates a native session.

```sh
export OPENCODE_URL=http://127.0.0.1:4096
export CIRAK_ALLOWED_ROOTS=/absolute/project/root
export CIRAK_ALLOWED_SESSIONS=ses_EXISTING_NATIVE_ID
# Writer only: provision an existing 0700 directory owned by the service user.
# Every writer on this host MUST share its inodes; never delete live lock files.
export CIRAK_WRITER_LOCK_DIR=/var/lib/harness-bridge/writer-locks
# For additional read-only instances instead: CIRAK_READ_ONLY=1 (no writer lock).
# Set CIRAK_TOKEN securely (at least 32 characters).
# Set OPENCODE_SERVER_PASSWORD securely if the native server requires Basic auth.
go build -o /tmp/cirak ./cmd/cirak
/tmp/cirak
/tmp/cirak version   # the module version, revision and toolchain
```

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

`CIRAK_ALLOWED_ROOTS` is an OS path-list (`:` on Ubuntu);
`CIRAK_ALLOWED_SESSIONS` is a comma-separated list of native IDs. Both are
required. The single bearer token represents the local principal with that ACL.
Both lists must name only sessions in workspaces whose `.opencode` content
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
