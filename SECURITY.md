# Security policy

Found a security problem in Cirak? Please tell us privately, not in a public issue.

## Report a vulnerability

1. Open the repository's **Security** tab.
2. Choose **Report a vulnerability**.
3. Say which version or commit you used, on which system, how to reproduce it in the fewest steps, and what an attacker gains.

Do not put a token, a password, a private key, the contents of a session or a provider's login in the report. If the problem needs a secret to show, say how to reproduce it without the value.

This is the only way to report a vulnerability: the project has no security mail address.

## Supported versions

Only the latest minor of the latest release gets fixes. Older lines may get none, and no backport is promised.

| Version | Supported |
|---|---|
| the newest release candidate of 0.1.0 | Yes |
| older release candidates | No |

Cirak is supported on Linux (x86-64 and ARM64). macOS builds are experimental; Windows is not supported (use WSL2).

## What to expect

Cirak is maintained by one person, as time allows. There is no promised time for an answer or a fix. A confirmed problem is fixed in the next release when that is practical. Please give it a reasonable time before you publish the details; you are credited if you wish.

## Scope

In scope: the `cirak` program and what Claude can reach through it, `install.sh`, the configuration and the `init`, `doctor` and `config check` commands, the console, the packaged service files, and this documentation.

Out of scope: problems in OpenCode, Claude or Claude Code, the operating system, a reverse proxy or a sign-in provider: please report those to their makers.

How Cirak protects what it holds, and where that stops, is written down for developers in [docs/CONTRACTS.md](docs/CONTRACTS.md).
