# ADR-038 record: a run with no tool is not asked for a tool sandbox (task #1841)

Status: as built. Not a D-item; it changes no decision, it fixes the rule that picks which runs the container start asks for the tool sandbox.

## What was wrong (live, rc.20)

`spawner.Start` (`internal/workspace/docker/claude.go`) probed every argv that was not exactly the single_user shape (`--permission-mode default` once). The create bootstrap of a
read-only single_user root runs `--permission-mode dontAsk ... --tools ""` (`claudecode.BuildCreateArgv`), so it was taken for the worker profile. In the container (all
capabilities dropped, Docker's default seccomp) bubblewrap cannot make namespaces: `cirak-ws-run probe-sandbox` printed `sandbox not active: bubblewrap failed`, the start was
refused before any exec, and `create_session` answered `UNKNOWN_OUTCOME ... a session may exist`, although nothing had run.

## The rule

A run is not probed when `claudecode.IsToolless(argv)` is true, and only then (besides the single_user shape that already was not probed). `IsToolless` is a **closed rule over
the whole canonical argv**, never the absence of a word: exactly `-p --session-id <uuid> --output-format stream-json --verbose [--model <m>] --permission-mode dontAsk
--permission-prompts none --setting-sources user --strict-mcp-config --settings <doc> --tools "" --disallowedTools mcp__* --max-turns 1` and nothing after it, with the settings
document strictly decoded into the single-user document (unknown field refused, one JSON value, hooks disabled, the two disable variables as the only environment, reads outside the
working directory blocked). The worker argv, every near miss (a tool, another mode, two turns, an extra or trailing word, hooks in the settings, no argv) and everything the rule does
not know is still probed. The rule is a shape rule: `CheckArgvCreate` (home and deny list) still runs before the exec.

## A refusal before any exec is definite

`runner.StartRefusal` (`StartRefusedWord() string`) marks a `Spawner.Start` error that happened before any exec of the run existed; the docker spawner marks its closed workspace
errors (the sandbox probe, the holders check, the spec mapping) that way. A create whose bootstrap start is refused so returns `Started=false`, `Refusal=<closed word>` and
`FORBIDDEN <word>: ... no session was made`; `create_session` then frees the key, gives the hourly unit back, and the Bridge's one `session create` line carries `refusal=<word>`.
Every other Start error keeps its meaning (a child may exist, outcome failed).

## Not changed

No seccomp profile, no capability, no privileged mode, no `sandbox` key in any settings document. The worker profile still starts only after an active sandbox.

## DESIGN-QUESTION SANDBOX-CREATE-DQ-1: the worker profile in a container

A run that may write files and run commands (the worker profile) cannot use bubblewrap in this container: it has every capability dropped and the default seccomp profile, which refuse
the namespaces bubblewrap needs, so the worker profile does not start in a workspace (`workspace_sandbox`, by design). Options:

1. **The container as the only boundary.** No tool sandbox in the workspace: the probe is not asked for the worker profile, the container is the boundary (own uid, no host path
   beyond the workspace tree, egress through the proxy, caps dropped, `no-new-privileges`). Smallest change, no new kernel surface. Cost: a tool in the run can reach everything the
   container can (the workspace's tree, the proxy, the Claude token file as mounted), with no second layer inside; the Claude docs themselves say the bash sandbox "isn't a security
   boundary" and advise a container or VM to limit what Claude Code can reach, and that is what this option relies on. The probe's meaning ("the run is inside a sandbox") would be replaced
   by "the run is inside the workspace container"; the config word and the audit must say so.
2. **A seccomp profile for the workspace's container only, allowing user namespaces** (`unshare`/`clone` with `CLONE_NEWUSER`, plus what bubblewrap needs: mount namespaces inside the
   new user namespace). Keeps two layers. Cost: user namespaces are a large kernel attack surface that Docker's default profile removes on purpose; capabilities stay dropped, but a
   kernel bug in namespace code is then reachable from a model-driven process; the profile is one more file to pin, ship and review per Docker version, and rootless Docker (this
   deployment) needs its own check (the AppArmor `apparmor_restrict_unprivileged_userns` sysctl on Ubuntu can still refuse it).
3. **The CLI's weaker nested mode.** The current official pages (https://code.claude.com/docs/en/sandboxing, `sandbox-environments`, `sandbox-troubleshooting`, read 25 Dec) document
   `sandbox.enableWeakerNestedSandbox` ("Run the Linux sandbox inside an unprivileged container"; the troubleshooting page ties it to `Can't mount proc on /newroot/proc` and says it
   "exposes process information that the sandbox would otherwise hide"), and `sandbox.failIfUnavailable` (without it the CLI runs commands unsandboxed when the sandbox cannot
   start). The full text of the `enableWeakerNestedSandbox` warning in the settings reference was not read and must be checked before a decision. Cost: a weaker layer inside a
   container that already is the boundary; it needs `sandbox.enabled` and `failIfUnavailable: true` in the worker's pinned settings (a settings key the worker document does not
   carry today, an ADR-035 change), and the probe would have to ask the CLI, not bubblewrap, whether the weaker mode is active.

**Recommendation: option 1 now, option 3 later if the CLI's text allows it.** The container is already the boundary the workspace design pins (ADR-038 A2/A4); a tool sandbox that
cannot start gives no protection and only stops the profile. Option 2 adds the largest new risk for a layer the container does not otherwise lack. Option 1 needs a decision (it
changes what "worker profile" promises in a workspace), so it is not built here.
