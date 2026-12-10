# Cirak attach (ADR-037)

A first-party code-server extension. It opens an OpenCode session of the Cirak console in a terminal (`opencode attach <url> --session <id>`) when the session is idle and you confirm.

Settings (all required for an attach; there are no defaults for URLs or paths):

| Setting | Meaning |
|---|---|
| `cirakAttach.consoleUrl` | The console, a loopback URL. Read with GET `/api/state` only. |
| `cirakAttach.opencodeBinary` | Absolute path of the `opencode` client. |
| `cirakAttach.opencodeUrl` | `harness.opencode.url`, a loopback URL. |
| `cirakAttach.opencodeUsername` | `harness.opencode.username`, only if it is not `opencode`. |
| `cirakAttach.opencodePasswordFile` | `harness.opencode.password_file` (absolute, `0600`, yours): passed through the environment, never in argv or a log. |

Build and check (Node 22.13 or later, no package manager, no network):

    node build.mjs            # dist/cirak-attach-0.1.0.vsix and dist/PROVENANCE.json
    node build.mjs --check    # rebuild and compare with PINNED.json
    node build.mjs --pin      # after a reviewed source change
    node --test test/         # the extension's own tests

Install from the file, never from the marketplace: `code-server --install-extension dist/cirak-attach-0.1.0.vsix`. The `.vsix` is a build output and is not committed.
