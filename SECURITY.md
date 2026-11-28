# Security policy

Cirak is a local-first MCP bridge for coding-agent sessions. Security reports are welcome and should be handled
privately.

## Report a vulnerability

Use **GitHub private vulnerability reporting**:

1. Open the repository's **Security** tab.
2. Choose **Report a vulnerability**.
3. Describe the issue with the affected version/commit, platform, a minimal reproduction, and the impact.

Do **not** open a public issue for a suspected vulnerability, and do not include tokens, passwords, private keys,
session contents, or provider credentials in the report. If a proof of concept needs a secret, describe how to
reproduce it without the value.

There is no security email address for this project. Private vulnerability reporting is the only supported channel.

## Supported versions

Only the **latest minor of the latest release** is supported (ADR-026 §5.3). Older lines may receive no fix, and no
backport is promised.

| Version | Supported |
|---|---|
| 0.1.x (latest minor) | Yes |
| < 0.1.0 | No |

The supported platforms are linux/amd64 and linux/arm64 with the tested OpenCode version (1.19.4). darwin builds are
experimental and core-features-only; Windows is not supported.

## Response expectations

Cirak is maintained by a single person on a **best-effort** basis. There is **no SLA**, no guaranteed acknowledgement
time, and no guaranteed fix time. Reports are triaged as time allows; a confirmed issue is fixed in the next release
when practical. Please allow a reasonable coordinated-disclosure window before publishing details. Credit is given on
request.

## Scope

In scope: the `cirak` binary and its MCP surface, `install.sh`, the configuration file/`init`/`doctor`/`config check`
paths, the read-only dashboard, the packaging unit/scripts, and this documentation. Out of scope: vulnerabilities in
OpenCode, Claude/Claude Code, the operating system, a reverse proxy, or a provider API; report those upstream. The
security model and its known limits are described in the README, `docs/CONTRACTS.md`, and ADR-006/ADR-009/ADR-010.
