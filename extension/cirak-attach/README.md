# Cirak attach (ADR-037)

A first-party code-server extension. It opens an OpenCode session of the Cirak console in a terminal (`opencode attach <url> --session <id>`), or a Claude Code session (`claude --resume <uuid>`), when the session is idle, no other writer holds it and you confirm. For Claude the Bridge's single-writer process scan must say `none` (ADR-035 section 4 S3); otherwise you get the console detail view and instructions, never a second writer.

Settings (all required for an attach; there are no defaults for URLs or paths):

| Setting | Meaning |
|---|---|
| `cirakAttach.consoleUrl` | The console, a loopback URL. Read with GET `/api/state` only. |
| `cirakAttach.opencodeBinary` | Absolute path of the `opencode` client. |
| `cirakAttach.opencodeUrl` | `harness.opencode.url`, a loopback URL. |
| `cirakAttach.opencodeUsername` | `harness.opencode.username`, only if it is not `opencode`. |
| `cirakAttach.claudeBinary` | Absolute path of the `claude` client (Claude sessions only). |
| `cirakAttach.claudeConfigDir` | `CLAUDE_CONFIG_DIR` of the Claude worker profile (absolute); empty means the variable is not set. Never taken from the link. |
| `cirakAttach.opencodePasswordFile` | `harness.opencode.password_file` (absolute, `0600`, yours): passed through the environment, never in argv or a log. |

Build and check (Node 22.13 or later, no package manager, no network):

    node build.mjs            # dist/cirak-attach-0.1.0.vsix and dist/PROVENANCE.json
    node build.mjs --check    # rebuild and compare with PINNED.json
    node build.mjs --pin      # after a reviewed source change
    node --test test/         # the extension's own tests

Install from the file, never from the marketplace: `code-server --install-extension dist/cirak-attach-0.1.0.vsix`. The `.vsix` is a build output and is not committed.

A busy session is watch-only. The banner offers the console detail page or "Tell me when it is idle": the extension then polls the console (GET only, every 5 s, at most 5 minutes, under a progress notification with a Cancel) and offers the writer attach, with the usual confirmation and re-check, only when the session reads idle. It never interrupts a run, releases a guard or answers a question: the take-over text lists the commands you run yourself. A session whose state is unknown, or whose single-writer scan is unknown, cannot resolve by waiting: only the detail page is offered (D71).
