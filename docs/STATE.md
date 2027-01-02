# The state of Cirak: every way it runs and every way in

Written 2027-01-01 from `main` at `09577a47` (release candidate rc.32 is out). It is a reading of the repository, its documents, its workflows and the public run lists of the CI. Nothing was run, and no live configuration was read. It changes no code and no decision; section 6 is a proposal, and the maintainer decides.

**Where I could not tell, the text says "not known".** Paths and issue numbers stand in their own column, so the text stays readable.

## How to read "proven by"

| Word | Means |
| --- | --- |
| **Live** | The maintainer ran it on his own server and a dated record of his output is in the repository. |
| **Used** | The maintainer runs it on his own server; the desk has seen his own outputs (December 2026 to January 2027, rc.20 to rc.32). No dated record of it is in the repository. |
| **Trial** | A GitHub workflow that runs the whole way on a clean runner. |
| **CI real** | A CI test that uses the real thing (a real Docker daemon, a real Keycloak, a real kind cluster). |
| **Fake** | A test against a stand-in (a fake CLI, a fake server, a fake `systemctl`). |
| **Nothing** | No test and no record. |

Two facts that hold for the whole document:

- **The only Live records are from November 2026** (`docs/evidence/`, 2026-11-03 to 2026-11-21), under the old name "harness-bridge", on a hand-made system unit. There is no later record. The README says the maintainer uses Cirak every day; that sentence is not a record. One later document (`docs/deploy/EDITOR_LIVE.md`, 2026-12-30) mentions his live rc.28 console (a 502 on "Open in VS Code"), with no output kept.
- **The maintainer's own outputs of December 2026 and January 2027**, seen by the desk but not kept here, show his server running Cirak and its console as systemd user units (rc.20 to rc.32), OpenCode under its own user, rootless Docker workspaces with Claude Code agents (layout 2), publishing to GitHub, and the console behind his proxy: those ways are **Used** below.
- **The first-install trial has never passed.** `first-install-trial.yml` ran 16 times (the public run list, 2027-01-01 16:42 UTC): 16 failures, no success.

## 1. Every way Cirak itself can run

| Way | How it is set up | Keys it needs | Proven by | Another way does the same | Paths |
| --- | --- | --- | --- | --- | --- |
| **Host, systemd user unit** | `install.sh` (or the deb or rpm), `cirak init`, `cirak start`. `start` writes a user unit and enables it; with no user manager it runs in the foreground (normal on WSL2). | Config file, token file (7 days), OpenCode already running on 127.0.0.1:4096, a public HTTPS address for Claude. | Fake (a fake `systemctl`). **Used**: the maintainer's server runs `cirak.service` as a user unit (rc.20 to rc.32). Whether `cirak start` wrote his unit or he wrote it himself: not known. Live only for the old hand-made unit of November. | The packaged system unit; the container. | `cmd/cirak/unit.go`, `service.go`, `init.go`; `docs/QUICKSTART.md` |
| **Host, packaged system unit** (deb, rpm) | Install the package; unit `cirak.service` (user `cirak`, `LoadCredential` for the token, `/etc/cirak/cirak.env`). The optional sockets and directories are commented out in the unit. | Token in `/etc/cirak/token`, the env file. | CI real: `packages.yml` installs the snapshot packages in Debian and Fedora containers that run systemd. The rc.32 release carries the deb and rpm. | The user unit. | `packaging/cirak.service`, `tests/packages/run.sh`, `.github/workflows/packages.yml` |
| **Container, Docker Compose** | Download `compose.filtered.yaml` and `.env.example` from a tag, edit `.env`, `docker compose up -d`. Four services: Docker filter, init (writes config, token, certificate), Cirak, console on 127.0.0.1:8444. | `CIRAK_IMAGE` (by digest), `CIRAK_SUBNET`, `CIRAK_IP`, `CIRAK_LISTEN`, `CIRAK_PUBLIC_ORIGIN`, a name, `CIRAK_REMOTE_ALLOW`, `CIRAK_CONSOLE_PORT`, `CIRAK_FILTER_UID`. | CI real for the filter and for `container-init` against the runner's Docker. Fake or lint for the rest. **No image is published**, so nobody can follow the README steps today. Live: nothing. | Host install. | `deploy/cirak-container/`, `docs/deploy/CIRAK_CONTAINER.md`, `ci.yml` (`TestRealDocker*`); image workflow only as text: `docs/deploy/image-workflow.yml.txt` |
| **Container, `compose.yaml` (socket mounted)** | The variant that mounts the rootless socket directory. | `CIRAK_IMAGE`, `CIRAK_WS_SOCKET_DIR`, `CIRAK_WS_SOCKET_GID`. | Nothing. The document says it is not supported and that a container user's use of the socket is unverified. | The filtered variant. | `deploy/cirak-container/compose.yaml` |
| **Container, with workspaces** (`compose.workspaces.yaml`) | A second `-f` file on top of the filtered one. | `CIRAK_DATA`, `CIRAK_APPS` (rc.31), a templates file, the rootless daemon's uid. | Fake or lint; `TestRealDocker*` covers the provider through the filter, not a whole Cirak in a container with a rootless daemon. Live: nothing. | `first-install.sh` does the same by script. | `deploy/cirak-container/compose.workspaces.yaml` |
| **`first-install.sh`** | `bash first-install.sh --image X@sha256:… --workspace-image Y@sha256:… --orgs ORG --name NAME` on Debian or Ubuntu with Docker 26 or later. Shows a plan, asks once, can be re-run, `undo` reverses it. Installs the rootless Docker package, makes user `cirakws`, the socket `/run/cirak-ws-sock`, the state tree, `.env`, runs both compose files. `--add-docker-apt-source` adds Docker's apt source (key and one file, recorded). | The two images (none published), `--orgs`, `--name`, sudo. | **Trial: 16 runs (2027-01-01 16:42 UTC), 0 green.** The script alone: fake `sudo` and system commands. Live: nothing. | Compose by hand. | `deploy/cirak-container/first-install.sh`, `.github/workflows/first-install-trial.yml`; #3106 (TRIAL-FIX-4) |
| **Kubernetes** | `kustomize edit set image`, `kubectl apply -k`; namespaces `cirak` and `cirak-workspaces`. | Your own image, a network plugin that enforces policies, `workspace.provider=kubernetes`, storage and runtime class. | CI real: a kind cluster (`kubernetes.yml`, last run green 2026-12-31) drives two workspaces with the real egress proxy; **its Cirak Deployment is a stand-in image, so Cirak itself never runs in it.** Live: nothing. | Docker workspaces. | `deploy/kubernetes/`, `.github/workflows/kubernetes.yml`, `internal/workspace/kubernetes` |
| **The person's own machine** | Owner: `machines.listen` (loopback), registry file; `cirak machine code/pending/approve`. Machine: `cirak machine join HOST --server-key … --code -`, over an SSH tunnel. | `machines.*` keys, `server.role`, `node.*`. | Fake (two Cirak on loopback); a real Traefik only for the PROXY header. Not built: placement is called from no program, the node's run loop. Off in every release. | Running on the server. | `internal/machine`, `cmd/cirak/machines*.go`, `docs/deploy/MACHINES*.md` |
| **Install paths** | `install.sh` (checksum always, cosign when present); `cirak upgrade [--channel rc]`; brew and npm "from v0.1.0". | — | `install.sh`, `upgrade`: Fake (mirror, temp trees). brew, npm: `channels.yml` is skipped for a release candidate, so **neither has ever been published**. The README still pins rc.26. | — | `install.sh`, `cmd/cirak/upgrade*.go`, `packaging/`, `.github/workflows/channels.yml` |

## 2. Every way the agents run

| Way | How it is set up | Keys it needs | Proven by | Another way does the same | Paths |
| --- | --- | --- | --- | --- | --- |
| **OpenCode on the host** | An `opencode` server on loopback as the Bridge's own user; Cirak never starts it. | `harness.opencode.url`, `.username`, `.password_file`, `.models`, `.agents`. | **Live**, 2026-11-21 (create, prompt, archive, close), on an old binary. The maintainer has since moved to OpenCode under its own user (next row). | Claude Code. | `docs/evidence/R7_EVIDENCE_2026-11-21.md`, `H5_EVIDENCE_2026-11-21.md`, `internal/adapters/opencode` |
| **OpenCode under its own user** (`cirak-oc`) | `scripts/ops/opencode-separate-user.sh check/apply/login/verify/rollback` as root. | `harness.opencode.url` fixed to `http://127.0.0.1:4196`. | Fake (stub service managers, PR #1629). **Used**: the maintainer's OpenCode runs under its own user on port 4196. | OpenCode on the host. | `docs/deploy/OPENCODE-SEPARATE-USER.md`, `scripts/ops/opencode-separate-user.sh` |
| **Claude Code on the host, two users** (default `harness.claude.mode`) | A service user for the CLI behind a root-owned wrapper; a sessions file; history directory. | `harness.claude.mode/.command/.sessions_file/.history_dir/.home/.deny_paths/.models/…` | **Live**, 2026-11-21: the hostile-root credential canary (run 3 pass, runs 1 and 2 failed before fixes), with decoy credentials. The worker profile live check (ADR-035 S4): every result "not exercised". | Single user; a workspace. | `docs/evidence/R6_EVIDENCE_2026-11-21.md`, `docs/deploy/CLAUDE_CODE_RUNBOOK.md`, `docs/runbooks/ADR-035-S4-live-check.md`, `internal/adapters/claudecode` |
| **Claude Code on the host, single user** | `cirak init --claude` or `harness.claude.mode: single_user`; the CLI runs as the Bridge user with generated settings. Off by default. | As above. | Fake CLI only. A live `IDENTITY_MISMATCH` is mentioned (#809) with no dated record; the canary result file is not in the repository. | Two users. | `internal/acceptance/su_*_test.go`, runbook section 8 |
| **Workspace, rootless Docker** | `workspace-host.sh check/apply` makes a rootless daemon under `cirak-ws` and a socket; you build the image and pin it by digest; templates file; egress-proxy image. Layout 2: `/work/<agent>` for each agent. | `workspace.provider=docker`, `.templates_file`, `.state_dir`, `.artifact_dir`, `.apps_dir`, `.docker.host`, `.egress_proxy_image`, `.default_template`, … | CI real: `TestRealDocker*` on the runner's daemon (not the rootless setup). **Used**: the maintainer's server runs rootless Docker workspaces with Claude Code agents in layout 2; no dated record. The release notes' live sitting (D153) has no dated record either. | Volume mode; Kubernetes. | `scripts/ops/workspace-host.sh`, `internal/workspace/docker`, `cmd/cirak/workspace*.go`, `docs/runbooks/ADR-038-*` |
| **Workspace, Docker volume mode** | For a root daemon (ordinary Docker, Docker Desktop): named volumes with `Subpath`, a filter in front of the socket. | `workspace.docker.mode=filtered`, `.state_volume`, `.apps_volume`, `workspace.apps_dir`. | CI real (`dockervolume_realdocker_test.go`, `dockerfilter_realdocker_test.go`). Not on the maintainer's server as far as the repository says. | Rootless bind mode. | `internal/workspace/docker/volumemode.go` |
| **Workspace, Kubernetes** | See section 1. Pods with PVCs, a proxy pod, a witness sidecar. | `workspace.kubernetes.*` | CI real (kind); never the real Cirak. Not built: OpenCode, console workspace pages, publishing, Archive and Delete, idle stop. | Docker. | `internal/workspace/kubernetes`, `deploy/kubernetes/README.md` (says "refused": out of date, the provider opens) |
| **OpenCode in a workspace's container** (OC-C1, ADR-038 A19 parts 2 and 3, task #3201) | `cirak workspace apps build --opencode FILE` (the operator's own OpenCode program, sha256 said, in the parts volume as `bin/opencode`), a template with `apps.opencode` and the `opencode` harness, and `workspace.opencode_in_workspaces` on. The container's egress proxy then opens the exact model host of each account the profile holds a key for (a static table: anthropic, openai, openrouter, google, deepseek, opencode, opencode-go; a custom provider opens nothing), and a template with no host at all is refused (`workspace_no_model_host`). | `workspace.opencode_in_workspaces` (default off, docker only, needs `egress_proxy_image`), `apps.opencode`, `--opencode`. | **With the switch on, a held key opens its provider's host for EVERY harness of the template (a Claude Code agent in a two-harness template can reach it too); with it off, nothing is added and the list is the one of rc.32. The console's profile page does not show these hosts yet.** Fake daemon and trial stage 10 (the exec road: end of stdin, relay both ways, no relay left after a hang-up; the desk runs it). **Not built and not tried:** an OpenCode session in a workspace (a create of OpenCode on a templated root is refused with `workspace_opencode_one_agent`: an OpenCode agent has a container of its own, opening it is A19 part 4), `ocroute` for workspaces (part 4), the first install's `--opencode-binary` (part 8), probe 2 (the server's password against the agent's user) and the number of relay execs of a page: each needs the OpenCode program and an account key. | The host's OpenCode. | `internal/workspace/docker/modelhosts.go`, `appsbuild.go`, `docs/adr/ADR-038-A19-*.md` |
| **Remote node** | See "own machine". | `machines.*` | Fake. | — | `internal/machine` |
| **Layout 1** (one repository at `/work`) | Every workspace made before layout 2. | — | Fake. Whether any real layout-1 workspace exists: not known. | Layout 2, the default for new workspaces (git 2.46 or later in the image); layout 2 is **Used** on the maintainer's server. | `internal/workspace/seed`, `workspace.go:205` |
| **Sessions without a project** | A lifecycle root (`acl.roots`) with no project; with a `template` only on a non-host provider. | `acl.roots` | Live for the host root (create, archive, close, 2026-11-21); Docker or Kubernetes for a root: not known. | A project's agent. | `internal/workspace/settings.go:419` |

## 3. Every way in

| Way | How it is set up | Keys it needs | Proven by | Another way does the same | Paths |
| --- | --- | --- | --- | --- | --- |
| **Chat's connector, static token** (default) | `cirak connect` prints the address (`…/mcp`) and an `Authorization: Bearer` header; paste both into Claude, Settings, Connectors. | `server.public_origin`, `token.file`, `token.expires`, `limits.token_max_lifetime` | **Live**, 2026-11-03 and 2026-11-04 (real claude.ai, custom connector, with wrong-token tests). The ingress in front of it is not named there. | OAuth. | `docs/evidence/R3A_…`, `R3B_…`, `docs/QUICKSTART.md` section 4 |
| **Chat's connector, OAuth** | `cirak oauth client`, restart, add the connector with "Your own OAuth client", `cirak oauth pair`. | `auth.mode` (`both` or `oauth`), `auth.oauth_store` | Fake. The guide says it has not been tried against claude.ai; its live check "has not been run". Not built: dynamic client registration, a console page, console approval. | The static token. | `docs/deploy/OAUTH.md`, `docs/runbooks/ADR-039-S6-live-check.md` |
| **HTTPS in front of the connector** | One of: Caddy (example file), Traefik (prepared procedure), `cirak connect --tunnel cloudflared` (quick tunnel; the address changes each start; refused in OAuth mode). **Cirak does not do this for you.** | DNS, certificate, proxy. | Caddy: nothing. Traefik: "prepared, not observed"; its findings are in another repository I did not read. Tunnel: fake `cloudflared`. The maintainer's console stands behind his own proxy (**Used**); which product it is, and whether the connector uses the same one: not stated. | Each other. | `docs/deploy/Caddyfile.example`, `PRIVATE_HTTPS_PREPARATION.md`, `TRAEFIK_PRIVATE_BACKEND.md`, `cmd/cirak/connect_tunnel.go` |
| **The console** | `cirak console serve` (a gate in front of the dashboard socket). Separate sockets for each write surface (projects, workspaces, settings, sign-in); without them it only reads. Run as a systemd user unit that the person writes (`cirak-console.service`): **Cirak writes no unit for the console**; `cirak restart` restarts it when it still runs a replaced binary (#1099). | `console.listen`, `.tls_cert`, `.tls_key`, `.hosts`, `.gate_secret_file`, `.allowed_identities`, `console.*_socket` | Fake (gate tests with forged headers). **Used**: behind the maintainer's proxy, as a user unit (rc.20 to rc.32); no dated record. The Compose setup serves it on 127.0.0.1:8444. | The connector's tools; the command line. | `internal/console/`, `docs/deploy/CONSOLE.md`, `DASHBOARD.md`, `cmd/cirak/staleunits.go` |
| **Sign-in: proxy** (`console.login=proxy`, default) | Traefik with oauth2-proxy forwards `X-Cirak-Console-Gate` and identity headers. GitHub sign-in is this, outside Cirak; Cirak has no GitHub console login. | `console.gate_secret_file`, `.allowed_identities`, `.trusted_proxies` | Fake. The maintainer's console is behind his proxy (**Used**); whether his proxy sends the gate and identity headers (`console.login=proxy`, the default) or he uses another sign-in: not stated. | Password; Keycloak. | `docs/deploy/CONSOLE.md` |
| **Sign-in: Cirak's own password** | One-time setup code from the log, then a password of 12 characters or more. | `console.password_dir`, `.trusted_proxies` | Fake. The trial drives it, and the trial has never passed. | Proxy; Keycloak. | `internal/passauth`, `internal/console/passlogin.go`, `docs/deploy/LOGIN_PAGE.md` |
| **Sign-in: Keycloak** (any OpenID Connect provider) | The Sign-in page plus codes from `cirak console login …`. | `console.login=both`, `.hosts`, `.login_state_file`, `.login_settings_file`, `.login_socket` | CI real (a real Keycloak container; realm made through the admin API). Live: none. The guide marks every screen label but six "not verified". Not built: a second provider. | Proxy; password. | `internal/console/keycloak_ci_test.go`, `docs/deploy/LOGIN_KEYCLOAK.md` |
| **The editor** | The host's own code-server behind a proxy works. A workspace's editor does not open in a browser: the gate's `/w/<id>/` route is never built in production. The attach extension opens a session in a terminal. | `console.code_url`, `.code_hosts`; `workspace.code_server_exec_relay`; `cirakAttach.*` | Host code-server: not known. Workspace editor: off by design of the doc. Extension: Fake; "unverified in a live code-server"; the rc.32 release carries the `.vsix`. | The command line. | `docs/deploy/EDITOR_LIVE.md`, `extension/cirak-attach`, `docs/internal/CONSOLE.md` |
| **The command line** | `cirak` subcommands. For a person: `init`, `start`, `stop`, `restart`, `status`, `uninstall`, `doctor`, `connect`, `config check/import`, `token rotate`, `oauth …`, `upgrade`, `autoupdate`, `publish forget`, `claude extensions`, `worker`, `console …`, `workspace apps/cache/delete`, `machine …`, `node …`, `version`, `help`, `serve`. Operator only: `admin release-guard`. Not run by hand: `clone-credential`, `project-credential`, `docker-filter`, `container-init`, `container-health`. | — | The program is tested as a built binary (`cmd/cirak/binary_test.go`); a live run of each subcommand: not known. | — | `cmd/cirak/help.go`, `main.go` |

## 4. Leftovers

"Read by" was checked with a search, not by reading every test. **Before moving a document, search the tests for its path: several tests read documents.**

| Leftover | What it is | Suggestion | Because | Paths |
| --- | --- | --- | --- | --- |
| `BRIDGE_*` environment names | 31 old names, read through v0.1.x with one warning each; v0.2 refuses them, v0.3 ignores them. | **Keep until v0.2**, hide from help and quickstart now. | The code and `internal/hygiene` tests read them. | `cmd/cirak/env.go` |
| `cirak doctor --from-unit`, `config import --from-unit` | Read a systemd unit's environment for hosts that used drop-ins before the config file. | **Hide** from basic help. | Only upgraders need them. | `cmd/cirak/configimport.go`, `unitenv.go` |
| Layout 1 guards | Code that refuses or handles `/work` as one repository. | **Keep**, tell the person in one line to make a new workspace. | Any old workspace still needs it. Whether one exists: not known. | `internal/publish/publish.go:124`, `internal/workspace/seed/seed.go` |
| "No project" group and "Can go" hint | Console grouping for workspaces made without a project. | **Keep.** | It is cleanup help. | `internal/dashboard/projects.go`, `workspaces.go` |
| Workspace states | `creating`, `running`, `stopped`, `dormant`, `deleted`, `failed`, `unknown`. Which are still produced: not known. | **Keep.** | They are in records on disk. | `internal/workspace/workspace.go:32` |
| `HARNESS_BRIDGE_SPEC.md` (root), `docs/H1_*` to `H4_*`, `P2_PERM_*`, `BACKLOG.md` | The first baseline and the MVP task and evidence files; the backlog says the Claude Code adapter is "not in MVP". | **Remove from the root, move to `docs/history/`.** | History, not guidance; the name is still in `AGENTS.md`. `H3_CONNECTOR_GUIDE.md` is nearer guidance: check first. | `HARNESS_BRIDGE_SPEC.md`, `docs/H*_*.md`, `docs/BACKLOG.md` |
| `docs/ROADMAP.md` (1009 lines) and `docs/ARCHITECTURE.md` baseline | "Harness Bridge" roadmap v1.4, status blocks from 2026-11. | **Move to history**; write one short current roadmap. | The first says the product is not built. | `docs/ROADMAP.md`, `docs/ARCHITECTURE.md` |
| `docs/evidence/`, `docs/research/`, `docs/decisions/`, most of `docs/runbooks/` | Dated records, feasibility papers, early decisions, live-check runbooks for the maintainer. | **Move to history**; keep `bridge-down.md` (the quickstart links it). | A new person does not need them. | as listed |
| `docs/deploy/CONFIG_MIGRATION.md`, `H5_RUNBOOK.md` | One old live host (`harness-bridge-private.service`, `/etc/harness-bridge`). | **Move to history.** | About a layout nobody else has. | `docs/deploy/` |
| `docs/SETTINGS-INVENTORY.md` | A design proposal for the settings page, not an inventory. I found no key marked deprecated. Deprecated keys: not known. | **Rename** it as design, or finish it as the reference. | Its name promises more than it holds. | `docs/SETTINGS-INVENTORY.md` |
| `cmd/privatecheck`, the dead hint in `stopreason.go` | Defaults that point to `/etc/harness-bridge/…`; a runbook hint to a file that is in another repository. | **Remove** `privatecheck` (only its own code uses it); **fix** the hint. | The hint sends a person to a file they do not have. | `cmd/privatecheck/main.go`, `cmd/cirak/stopreason.go:41` |
| `cmd/hb-claude-acceptance`, `cmd/mcpsmoke`, `cmd/smoke`, `scripts/spikes/` | Developer tools; nothing imports the first. | **Keep**, move under `tools/`. | Used by the maintainer. | `cmd/`, `scripts/spikes` |
| Operator scripts | `scripts/probe-traefik-real-address.sh`, `scripts/ops/*`. | **Keep**, move under a maintainer folder. | They are for his hosts. | `scripts/` |
| `docs/deploy/image-workflow.yml.txt`, `first-install-trial.yml.txt` | Workflow text kept as a document. | **Keep** until the image workflow is a real file. | No image is published. | `docs/deploy/` |

**Documents that disagree with the code** (the code is right in each case):

| Where | Says | The code |
| --- | --- | --- |
| `README.md`, `docs/QUICKSTART.md` | Install rc.26. | rc.32 is the newest release candidate. |
| `README.md` | Published branch is `cirak/<workspace>/<agent>`. | The README is wrong: since D168 a new branch is `<type>/cirak-<workspace>[-<agent>]` (`internal/publish/names.go`); `cirak/<workspace>/<agent>` is only the name of a branch published before D168. |
| `docs/CONTRACTS.md` (about line 1257) | "No pull request in this slice". | Pull requests exist. |
| `deploy/kubernetes/README.md`, ADR-038 A16 | `workspace.provider kubernetes` stays refused. | The provider opens (K8S-6, #2660). |
| `docs/deploy/CLAUDE_CODE_RUNBOOK.md` | The adapter is "still not wired". | It is (`cmd/cirak/claude.go`). |
| `docs/runbooks/ADR-038-A1-docker-live-check.md` | The Bridge does not use the Docker provider. | It does (`cmd/cirak/workspaceruntime.go`). |
| ADR-042, ADR-042 A2 | "Proposed, nothing built". | Parts are built. |
| `docs/deploy/LOGIN_PAGE.md` (ADR-031 A5) | "Proposed, built in its PR". | Built. |
| `docs/RELEASE_NOTES.md` (older entry) | The token is not yet accepted at `/mcp` for OAuth. | A later entry and the code say it is. |
| `docs/deploy/CIRAK_CONTAINER.md` | No release holds `container-init`. | rc.28 and later hold it (`cmd/cirak/containerinit.go`, commit `abda4f4e`). |
| `README.md` | "A single program, with no database". | The README is right: the History store is day files of JSON lines under `<workspace.state_dir>/history/` (ADR-045 section 3), not a database. |

## 5. From an empty server to the first finished job

Today, for the way that has a Live record (November 2026: host, OpenCode already running, existing sessions); steps 8 to 10 are the way the maintainer **Uses** (section 2), without a record. Every stop is marked **STOP**.

1. **Prerequisites.** Linux (x86-64 or ARM64), OpenCode 1.19.4 running as a server on loopback port 4096 (Cirak never installs or starts it), a Claude plan that allows a custom connector (whether a free plan does: not known). **STOP:** `cirak doctor` says "opencode is not reachable at … (is it running?)".
2. **Install.** `install.sh --version vX.Y.Z`. **STOP:** a wrong tag. The README pins rc.26 (see section 4).
3. **`cirak init`** (needs a terminal). Asks for the workspace root ("Create it (mode 0700)? [Y/n]" if missing), then "Press Enter to accept, or type the name of a line to change", then "Show the token now? [y/N]". **STOP:** refuses if the config exists (`--force`); "input ended before the answer" with no terminal. If OpenCode has a password, you must pass `--opencode-password-file`; how a new person learns this: not known. It writes a token that lasts 7 days.
4. **`cirak start`.** **STOP:** "no config file found; run cirak init first". Without a systemd user manager it runs in the foreground and needs a second terminal.
5. **`cirak doctor`.** Prints ok, warnings and REFUSED; `--fix` asks before a `chmod`. The README puts it here, the quickstart puts it last; neither says what to do on a warning.
6. **`cirak connect`.** **STOP:** "Claude Chat cannot reach 127.0.0.1: this Bridge is not in remote mode". You need a public HTTPS address: your own host with DNS, a certificate and a proxy (the repository gives only prepared documents and an example), or `--tunnel cloudflared` (asks "Continue with a Cloudflare quick tunnel? [y/N]", needs the `cloudflared` binary, must stay running, the address changes each time). Then paste the address and the Bearer header into Claude by hand.
7. **First conversation.** Ask Claude to list the sessions, then `send_prompt`, wait, read the result. Permission questions are answered in OpenCode or the console; the run waits until then. This is the whole way the quickstart walks, and the way that was Live in November 2026.
8. **A project, a workspace, an agent (the product's own way).** The quickstart stops here ("for developers"). You need: a rootless Docker daemon under a separate user (`workspace-host.sh`), an image you build and pin, a templates file, `cirak workspace apps build`, and keys `workspace.provider`, `.templates_file`, `.state_dir`, `projects.clone_root`, `projects.registry_dir`, `projects.remote_allow`, `projects.credential_file`. `cirak init` sets none of them, as far as I could see. In Chat: `onboard_repository` (an allowed `org/repo` only), then `create_session` with a project and no agent. **STOP:** an organisation not in the list is refused (the message: not known). **Nobody has a passing run of the scripted way** (`first-install.sh`: 16 trial runs, none green; and no image is published to give it).
9. **Publishing to GitHub** (off by default). A fine-grained token for one repository, three rulesets with empty bypass lists (a private repository may need a paid plan; then the runbook says leave publishing off), a credential helper script, `publish.enabled`, `publish.credential_file`, `publish.credential_helper`, a restart, then the console: paste the token, tick the statements, switch it on per project. **STOPs:** `publish_no_credential`, `publish_credential_rejected`, `publish_token_scope`, `publish_pr_refused`, `publish_unreachable`, `publish_layout_old`. The console sign-in needs a setup code from the log, or a provider. **Used** by the maintainer (publishing to GitHub); no dated record.
10. **Result.** `publish_branch` with a pull request title; a draft pull request appears at GitHub. You merge; Cirak never does.

## 6. Proposal: the shortest list, and what to drop or call experimental

This is a proposal. The maintainer decides.

**One way to make work from end to end.** "Host plus Docker workspaces plus Claude Code", because it is what the README sells. Its shortest list:

1. `install.sh` or the deb (Live: host; CI real: the packages).
2. `cirak init --claude` (single user) and `cirak start`.
3. HTTPS address and the static token in Claude (Live, November 2026).
4. `workspace-host.sh apply`, one image, a templates file, `workspace apps build`.
5. The keys of step 8 in section 5, and `cirak doctor` clean.
6. One project, `onboard_repository`, `create_session`, a prompt, `publish_branch`.

**Of these, Live has only steps 1 (old unit) and 3.** **Used** on the maintainer's server: a user unit (step 1), rootless Docker workspaces with Claude Code agents (step 4), publishing (step 6); no dated record. Step 2 differs: his agents run in workspaces, not as `cirak init --claude` on the host; steps 4 to 6 as a whole have no dated record. The shortest honest first goal is therefore **one dated, recorded run of steps 1 to 6 on the maintainer's server**, and a first-install trial that passes. Until then, "host, OpenCode, existing sessions" (section 5, steps 1 to 7) is the only way with a record.

**Could be called experimental before v0.1.0** (each has Fake or nothing):

| Way | Because |
| --- | --- |
| Kubernetes (Cirak and workspaces) | The Cirak Deployment in CI is a stand-in; five features not built; no image. |
| Your own machines and nodes | Off in every release; placement and the node loop not built. |
| OAuth for the connector | Never run against claude.ai; a static token does the same. |
| `compose.yaml` (socket mounted) | The document says unsupported. |
| The editor in a workspace | Cannot open in a browser by any setting. The host's code-server and the attach extension: unverified live. |
| Claude Code single user | Fake only; default is two users. (Decide which is the way.) |
| Several users, a file for an agent | Built, not connected. |
| Docker volume mode | CI real but not on his server. |
| Cirak's own password sign-in | Fake; trial never green. Keycloak has CI real; proxy is Fake. Keep one for v0.1.0 and call the others experimental. |

**Could be dropped:** Caddy example (no test), `compose.yaml`, `cmd/privatecheck`, the old-host documents (section 4). **Not before v0.1.0:** brew and npm (never published; `channels.yml` waits for a final release).

## 7. Not known (so nobody reads a guess)

- Whether the maintainer's user units were written by `cirak start` or by hand; which product his proxy is and whether the connector goes through it.
- Whether any layout-1 workspace still exists; which workspace states are still produced; which settings keys are deprecated.
- Whether a free Claude plan can add the connector.
- What the console and the tool show when an organisation is refused (the projects layer says "remote organisation is not in projects.remote_allow", `internal/projects/projects.go:111`).
- The contents of the `ix-deployment` repository (findings of the Traefik procedure).
