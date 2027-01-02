# SETTINGS-INVENTORY: every setting of Cirak, and which the console may change

Status: a record and a proposal, no code (task #2657). Written 2026-12-30 against `main` at `ddb07203` (rc.28 and what came after). Decisions it rests on: **D199** and **D200** (#117), the screens `F-*` (PR #2658). Everything below was read from the code and the ADRs on that commit; nothing was run against a live Bridge, console, provider or proxy. Where a statement is not verified it says so.

## 0. In short

- The schema has **127 keys** (`internal/config/schema.go`). I put each in one of three classes. D199 turned the third class from "only on the server" into "with a fresh sign-in and 5 minutes to keep it":
  - **free**: taste and limits that only narrow: 15 keys;
  - **second yes**: what widens (more projects, more agents, a longer run): 37 keys;
  - **sign-in + 5 min** (was: only on the server): roots, addresses, socket and key paths, who may sign in, anything by which someone in the console could widen their own reach: 75 keys.
- Only the **floor of D200 (8)** stays closed. Section 3 says exactly which paths and keys it holds. What exists today is a deny list for one harness mode, not that floor (section 3.2).
- **No key is changed by the console today.** The console changes other things: the provider's login state, a project's limits, the publish switches, harness profiles, the extension approval, and `worker add` (which edits the config file). None of that is a schema key, except that `worker add` writes the file (section 5).
- **No key is taken live.** Every key is read at start. I found no reload (`SIGHUP` appears only in the adapters and in the workspace idle code). So every change needs a new start: `restart` in the table.
- The maintainer's console stands behind an oauth2 proxy (`console.login=proxy`). A proxy header is not a second yes (D200 (1)). He needs the console's **own** sign-in: an OIDC provider whose tokens carry `auth_time` and honour `prompt=login` (`console.login=both`), or the password sign-in from a setup code. Section 6 has the details; neither is a step-up for settings yet, that route is new.
- My recommendation for the write path (section 7): an **overlay file of its own** that the Bridge merges over the operator's file and that the console writes; the operator's file is never rewritten; the merge is checked with `cirak config check` and the floor; the new start waits for working agents; the old overlay comes back by itself if the start fails or the owner does not press "keep" within 5 minutes.
- Five DESIGN-QUESTIONs at the end.

How to read the table:

- **Default**: the schema's documentation default (`Default:` in the code); the runtime applies its own. `(unset)` means no default.
- **Bridge takes it**: `restart` for all (see above).
- **Console today**: `no`, or what exists.
- **Class**: as above. For a doubtful key, the last column says why. A "doubtful" key is one where the direction of the change decides (a list that can grow or shrink, a limit that can rise or fall). The rule I propose for those: a change that only narrows is **free**; one that widens is **second yes**; the key's class in the table is the class of its *widening* direction, and the page tells which direction the change is. For keys whose class is **sign-in + 5 min** the direction does not matter.
- Class "free" for a key does not mean "no check": every change passes `cirak config check`, is audited and takes a restart.

## 1. The table

| Key | What it means | Default | Env name | Bridge takes it | Console today | Class | Why (doubtful keys) |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `server.listen` | The address the Bridge listens on. | `127.0.0.1:8080` | `CIRAK_LISTEN` | restart | no | **sign-in+5 min** | Moving it off loopback exposes the Bridge; the listen check (ValidateListen) still decides. |
| `server.read_only` | Turns every write of the Bridge off. | `0` | `CIRAK_READ_ONLY` | restart | no | **free** | Only narrows. Turning it off again widens, so off needs the second yes. |
| `server.public_origin` | The public https address the Bridge is reached by (remote mode). | (unset) | `CIRAK_PUBLIC_ORIGIN` | restart | no | **sign-in+5 min** | Decides who can reach it and what OAuth redirects accept. |
| `server.principal` | The name the Bridge gives the one owner in remote mode. | (unset) | `CIRAK_PRINCIPAL` | restart | no | **sign-in+5 min** | Names who is the owner. |
| `server.tls.cert_file` | Path of the Bridge's TLS certificate. | (unset) | `CIRAK_TLS_CERT` | restart | no | **sign-in+5 min** | A path to a file; wrong value stops the start. |
| `server.tls.key_file` | Path of the Bridge's TLS key (the value is never shown). | (unset) | `CIRAK_TLS_KEY` | restart | no | **sign-in+5 min** | Where a key lies; D200(7) allows changing the place, never showing the value. |
| `auth.mode` | How callers sign in: bearer, both or oauth. | `bearer` | `CIRAK_AUTH_MODE` | restart | no | **sign-in+5 min** | Decides who may sign in. |
| `auth.oauth_store` | Path of the grant store file of OAuth. | (unset) | `CIRAK_OAUTH_STORE` | restart | no | **sign-in+5 min** | A state path. |
| `token.file` | Path of the connector token file. | (unset) | `CIRAK_TOKEN_FILE` | restart | no | **sign-in+5 min** | Where the key lies. |
| `token.credential` | Name of a systemd credential that holds the token. | (unset) | `CIRAK_TOKEN_CREDENTIAL` | restart | no | **sign-in+5 min** | Where the key lies. |
| `token.expires` | Time after which the token is to be rotated (RFC 3339). | (unset) | `CIRAK_TOKEN_EXPIRES` | restart | no | **free** | A rotation deadline, not enforced; a later date widens nothing the lifetime limit does not bound. |
| `harness.opencode.url` | Where OpenCode is reached. | `http://127.0.0.1:4096` | `OPENCODE_URL` | restart | no | **sign-in+5 min** | Points the Bridge at another process that then runs agents. |
| `harness.opencode.username` | User name for OpenCode. | (unset) | `OPENCODE_SERVER_USERNAME` | restart | no | **sign-in+5 min** | Part of the sign-in to OpenCode. |
| `harness.opencode.password_file` | Path of the OpenCode password file. | (unset) | `OPENCODE_SERVER_PASSWORD_FILE` | restart | no | **sign-in+5 min** | Where a secret lies. |
| `harness.opencode.password_credential` | Name of the credential that holds the OpenCode password. | (unset) | `CIRAK_OPENCODE_PASSWORD_CREDENTIAL` | restart | no | **sign-in+5 min** | Where a secret lies. |
| `harness.opencode.models` | The models Chat may name for OpenCode. | (unset) | `CIRAK_OPENCODE_MODELS` | restart | no | **second yes** | A longer list widens what agents may use (and spend). |
| `harness.opencode.agents` | The OpenCode agents Chat may name. | (unset) | `CIRAK_OPENCODE_AGENTS` | restart | no | **second yes** | A longer list widens. |
| `harness.opencode.agent_permissions` | What each OpenCode agent may do (JSON). | (unset) | `CIRAK_OPENCODE_AGENT_PERMISSIONS` | restart | no | **second yes** | Widening a permission is a second yes; narrowing is free. Mixed edits count as widening. |
| `harness.claude.models` | The models Chat may name for Claude Code. | (unset) | `CIRAK_CLAUDE_MODELS` | restart | no | **second yes** | A longer list widens. |
| `harness.claude.command` | Path of the Claude Code program the Bridge starts. | (unset) | `CIRAK_CLAUDE_COMMAND` | restart | no | **sign-in+5 min** | Decides which program runs as the Bridge's user. |
| `harness.claude.sessions_file` | Path of the file of known Claude sessions. | (unset) | `CIRAK_CLAUDE_SESSIONS` | restart | no | **sign-in+5 min** | A state path. |
| `harness.claude.versions` | Which Claude Code versions are accepted. | (unset) | `CIRAK_CLAUDE_VERSIONS` | restart | no | **second yes** | Wider range accepts more programs. |
| `harness.claude.history_dir` | Directory of the Claude history store. | (unset) | `CIRAK_CLAUDE_HISTORY_DIR` | restart | no | **sign-in+5 min** | A state path; holds people's words. |
| `harness.claude.home` | The home directory Claude Code runs with. | (unset) | `CIRAK_CLAUDE_HOME` | restart | no | **sign-in+5 min** | Decides what it can read. |
| `harness.claude.model` | The default Claude model. | (unset) | `CIRAK_CLAUDE_MODEL` | restart | no | **free** | Taste; must lie in harness.claude.models. |
| `harness.claude.lang` | Locale for Claude Code runs (display only). | `C.UTF-8` | `CIRAK_CLAUDE_LANG` | restart | no | **free** |  |
| `harness.claude.mode` | two_user (a second user runs Claude) or single_user (Claude runs as the Bridge's user). | `two_user` | `CIRAK_CLAUDE_MODE` | restart | no | **sign-in+5 min** | single_user is much wider: the agent has the Bridge's own uid. |
| `harness.claude.path` | Directories a single_user Claude may reach. | (unset) | `CIRAK_CLAUDE_PATH` | restart | no | **sign-in+5 min** | Folders agents may reach (D199). |
| `harness.claude.deny_paths` | Directories a single_user Claude is kept out of. | (unset) | `CIRAK_CLAUDE_DENY_PATHS` | restart | no | **free** | Adding narrows, removing widens: removal is a second yes. The built-in deny list (see floor) is not in this key and cannot be removed. |
| `harness.claude.worker_roots` | Folders a Claude worker profile may work in; absent means no worker profile. | (unset) | `CIRAK_CLAUDE_WORKER_ROOTS` | restart | no | **sign-in+5 min** | Folders agents may reach. |
| `harness.claude.worker_egress` | Host names a worker may reach on the network. | (unset) | `CIRAK_CLAUDE_WORKER_EGRESS` | restart | no | **second yes** | A longer list widens. |
| `harness.claude.worker_account_extensions` | Lets the account's synced plugins and connectors load in worker sessions. | `0` | `CIRAK_CLAUDE_WORKER_ACCOUNT_EXTENSIONS` | restart | no | **second yes** | Widens; also needs the extension approval. |
| `harness.claude.worker_mcp_deny` | Connector names that never load in a worker. | `Indeed,ZipRecruiter,Expedia,Kiwi.com,lastminute.com,Windsor.ai,Remesh,Metaview,Crossbeam` | `CIRAK_CLAUDE_WORKER_MCP_DENY` | restart | no | **free** | Adding narrows; removing a name widens: second yes. |
| `acl.roots` | The folders sessions may live in. | (unset) | `CIRAK_ALLOWED_ROOTS` | restart | no | **sign-in+5 min** | The central widening key; the floor applies. |
| `acl.sessions` | The session ids that may be used (absent: any session under a root). | (unset) | `CIRAK_ALLOWED_SESSIONS` | restart | no | **second yes** | A longer list widens. |
| `writer.lock_dir` | Directory of the single-writer locks. | (unset) | `CIRAK_WRITER_LOCK_DIR` | restart | no | **sign-in+5 min** | State path. |
| `writer.admin_socket` | Path of the admin socket (restart guard, release). | (unset) | `CIRAK_ADMIN_SOCKET` | restart | no | **sign-in+5 min** | A socket path; whoever reaches it can release a guard. |
| `lifecycle.config_file` | Path of the lifecycle config (roots a session may be created in). | (unset) | `CIRAK_LIFECYCLE_CONFIG` | restart | no | **sign-in+5 min** | Names the roots; the floor applies to what it names. |
| `overlay.dir` | Directory of the archive overlay. | (unset) | `CIRAK_OVERLAY_DIR` | restart | no | **sign-in+5 min** | State path. |
| `workspace.provider` | host or docker: where agents run. | `host` | `CIRAK_WORKSPACE_PROVIDER` | restart | no | **sign-in+5 min** | Moves agents between the host and containers. |
| `workspace.templates_file` | Path of the workspace templates file. | (unset) | `CIRAK_WORKSPACE_TEMPLATES_FILE` | restart | no | **sign-in+5 min** | The templates carry the ceilings; a path swap swaps the ceilings. |
| `workspace.state_dir` | Directory of the workspace state. | (unset) | `CIRAK_WORKSPACE_STATE_DIR` | restart | no | **sign-in+5 min** | State path. |
| `workspace.artifact_dir` | Directory of the workspace artifacts. | (unset) | `CIRAK_WORKSPACE_ARTIFACT_DIR` | restart | no | **sign-in+5 min** | State path. |
| `workspace.docker.host` | Address of the Docker daemon. | (unset) | `CIRAK_WORKSPACE_DOCKER_HOST` | restart | no | **sign-in+5 min** | A different daemon is a different trust. |
| `workspace.docker.state_volume` | Name of the volume that holds the state tree (volume mode). | (unset) | `CIRAK_WORKSPACE_DOCKER_STATE_VOLUME` | restart | no | **sign-in+5 min** | State place. |
| `workspace.docker.apps_volume` | Name of the volume that holds Cirak's parts. | (unset) | `CIRAK_WORKSPACE_DOCKER_APPS_VOLUME` | restart | no | **sign-in+5 min** | State place. |
| `workspace.docker.uid_map` | The daemon's user map as the operator states it (the lines of its `/proc/<pid>/uid_map` joined by `;`), for Cirak in a container, which cannot read it. Filtered bind mode only. | (unset: read from `/proc`) | `CIRAK_WORKSPACE_DOCKER_UID_MAP` | restart | no | **sign-in+5 min** | The operator's word about the daemon's user map; a wrong one is refused by the proof on the first workspace. |
| `workspace.docker.daemon_uid` | The user id the daemon runs as (filtered mode). | (unset) | `CIRAK_WORKSPACE_DOCKER_DAEMON_UID` | restart | no | **sign-in+5 min** | The operator's word about the daemon; a wrong value breaks a check. |
| `workspace.docker.mode` | rootless or filtered socket. | `rootless` | `CIRAK_WORKSPACE_DOCKER_MODE` | restart | no | **sign-in+5 min** | Changes the daemon trust model. |
| `workspace.apps_dir` | Directory of Cirak's parts mounted into workspaces. | (unset) | `CIRAK_WORKSPACE_APPS_DIR` | restart | no | **sign-in+5 min** | State path. |
| `workspace.egress_proxy_image` | Image of the egress proxy (name@sha256). | (unset) | `CIRAK_WORKSPACE_EGRESS_PROXY_IMAGE` | restart | no | **sign-in+5 min** | Changes the program that filters network access. |
| `workspace.kubernetes.parts_image` | Image of the wrapper and the CLI on Kubernetes (name@sha256). | (unset) | `CIRAK_WORKSPACE_KUBERNETES_PARTS_IMAGE` | restart | no | **sign-in+5 min** | Decides the programs that run beside an agent's work. (Added after this record, K8S-6.) |
| `workspace.kubernetes.parts_copy` | Copy the parts by an init container instead of an image volume. | `0` | `CIRAK_WORKSPACE_KUBERNETES_PARTS_COPY` | restart | no | **sign-in+5 min** | How those programs reach the pod. (Added after this record, K8S-6.) |
| `workspace.kubernetes.storage_class` | Storage class of a workspace's claim. | (unset) | `CIRAK_WORKSPACE_KUBERNETES_STORAGE_CLASS` | restart | no | **sign-in+5 min** | Where the agents' files are kept. (Added after this record, K8S-6.) |
| `workspace.kubernetes.runtime_class` | Runtime class of a workspace's pod. | (unset) | `CIRAK_WORKSPACE_KUBERNETES_RUNTIME_CLASS` | restart | no | **sign-in+5 min** | Decides how a pod is kept apart from its node. (Added after this record, K8S-6.) |
| `workspace.default_template` | Template for a workspace Chat binds to a cloned project. | (unset) | `CIRAK_WORKSPACE_DEFAULT_TEMPLATE` | restart | no | **second yes** | Decides the ceilings and image of agent workspaces. |
| `workspace.code_server_exec_relay` | Lets the editor of a workspace be reached. | `0` | `CIRAK_WORKSPACE_CODE_SERVER_EXEC_RELAY` | restart | no | **second yes** | Opens an editor into a running workspace. |
| `workspace.opencode_in_workspaces` | Lets OpenCode run in a workspace's container (needs the egress proxy's image). | `0` | `CIRAK_WORKSPACE_OPENCODE_IN_WORKSPACES` | restart | no | **second yes** | Lets a model server run in a workspace, with its provider keys. |
| `workspace.start_min_free_gib` | Free disk a start of a workspace needs (1 to 64 GiB; unset: 2). | (unset) | `CIRAK_WORKSPACE_START_MIN_FREE_GIB` | restart | no | **free** | Raising it only refuses more; lowering it lets a start into a fuller disk: second yes under 2. |
| `workspace.host_disk_gib` | Most the disks of workspaces may add up to. | (unset) | `CIRAK_WORKSPACE_HOST_DISK_GIB` | restart | no | **second yes** | Higher widens. |
| `workspace.host_memory_mib` | Most the memory limits of running workspaces may add up to. | (unset) | `CIRAK_WORKSPACE_HOST_MEMORY_MIB` | restart | no | **second yes** | Higher widens. |
| `workspace.profile_secrets` | Opens the secrets gate for the docker provider. | `0` | `CIRAK_WORKSPACE_PROFILE_SECRETS` | restart | no | **second yes** | Opens secrets into workspaces; the runbook probes come first. |
| `workspace.registry_allow` | Registry hosts workspaces may pull from. | (unset) | `CIRAK_WORKSPACE_REGISTRY_ALLOW` | restart | no | **second yes** | A longer list widens. |
| `workspace.own_registries` | The operator's own registries (host + credential file reference). | (unset) | `CIRAK_WORKSPACE_OWN_REGISTRIES` | restart | no | **sign-in+5 min** | Names where credentials lie. |
| `permission.relay` | How Chat answers an agent's permission asks (reject_only by default). | `reject_only` | `CIRAK_PERMISSION_RELAY` | restart | no | **second yes** | Any value other than reject_only lets Chat approve. |
| `permission.incarnation` | Whether a permission survives a restart of the agent (off). | `off` | `CIRAK_PERMISSION_INCARNATION` | restart | no | **second yes** | On widens. |
| `dashboard.socket` | Path of the read-only dashboard socket. | (unset) | `CIRAK_DASHBOARD_SOCKET` | restart | no | **sign-in+5 min** | Socket path. |
| `dashboard.addr` | Address of the dashboard listener. | (unset) | `CIRAK_DASHBOARD_ADDR` | restart | no | **sign-in+5 min** | Address. |
| `dashboard.redact_extra` | Extra words the dashboard hides. | (unset) | `CIRAK_DASHBOARD_REDACT_EXTRA` | restart | no | **free** | Only narrows what is shown. |
| `console.listen` | Address the console gate listens on. | (unset) | `CIRAK_CONSOLE_LISTEN` | restart | no | **sign-in+5 min** | Address of the console itself; changing it can lock the owner out. |
| `console.tls_cert` | Console TLS certificate path. | (unset) | `CIRAK_CONSOLE_TLS_CERT` | restart | no | **sign-in+5 min** |  |
| `console.tls_key` | Console TLS key path (value never shown). | (unset) | `CIRAK_CONSOLE_TLS_KEY` | restart | no | **sign-in+5 min** |  |
| `console.socket` | Path of the dashboard socket. | (unset) | `CIRAK_CONSOLE_SOCKET` | restart | no | **sign-in+5 min** | Each write socket is a write path of the Bridge; its place is a reach key. |
| `console.projects_socket` | Path of the projects write socket. | (unset) | `CIRAK_CONSOLE_PROJECTS_SOCKET` | restart | no | **sign-in+5 min** | Each write socket is a write path of the Bridge; its place is a reach key. |
| `console.extensions_socket` | Path of the extension approval socket. | (unset) | `CIRAK_CONSOLE_EXTENSIONS_SOCKET` | restart | no | **sign-in+5 min** | Each write socket is a write path of the Bridge; its place is a reach key. |
| `console.profiles_socket` | Path of the harness profile socket. | (unset) | `CIRAK_CONSOLE_PROFILES_SOCKET` | restart | no | **sign-in+5 min** | Each write socket is a write path of the Bridge; its place is a reach key. |
| `console.github_client_id` | Client id of the GitHub device flow (public). | (unset) | `CIRAK_CONSOLE_GITHUB_CLIENT_ID` | restart | no | **free** | Not a secret; a wrong id breaks only the GitHub connect. |
| `console.workers_socket` | Path of the worker add socket. | (unset) | `CIRAK_CONSOLE_WORKERS_SOCKET` | restart | no | **sign-in+5 min** | Each write socket is a write path of the Bridge; its place is a reach key. |
| `console.login_socket` | Path of the login write socket. | (unset) | `CIRAK_CONSOLE_LOGIN_SOCKET` | restart | no | **sign-in+5 min** | Each write socket is a write path of the Bridge; its place is a reach key. |
| `console.workspaces_socket` | Path of the workspace start/stop socket. | (unset) | `CIRAK_CONSOLE_WORKSPACES_SOCKET` | restart | no | **sign-in+5 min** | Each write socket is a write path of the Bridge; its place is a reach key. |
| `console.hosts` | Host names the console answers to. | (unset) | `CIRAK_CONSOLE_HOSTS` | restart | no | **sign-in+5 min** | Decides which names are accepted (Host check). |
| `console.gate_secret_file` | Path of the secret between gate and Bridge. | (unset) | `CIRAK_CONSOLE_GATE_SECRET_FILE` | restart | no | **sign-in+5 min** | Where a secret lies. |
| `console.allowed_identities` | Who may sign in through the proxy. | (unset) | `CIRAK_CONSOLE_ALLOWED_IDENTITIES` | restart | no | **sign-in+5 min** | Who may sign in. |
| `console.login` | proxy, or both (proxy and one OIDC provider). | `proxy` | `CIRAK_CONSOLE_LOGIN` | restart | login state (shell code) | **sign-in+5 min** | Who may sign in. Today changed in the console as a state (login_state_file), with a shell code. |
| `console.login_providers` | The one OIDC provider (issuer, client id, secret file, identities). | (unset) | `CIRAK_CONSOLE_LOGIN_PROVIDERS` | restart | provider settings (shell code) | **sign-in+5 min** | Who may sign in. |
| `console.login_settings_file` | Path of the provider settings the console writes. | (unset) | `CIRAK_CONSOLE_LOGIN_SETTINGS_FILE` | restart | file only | **sign-in+5 min** | State path. |
| `console.login_allow_private_issuer` | Lets the operator's config name a provider on a private address. | `0` | `CIRAK_CONSOLE_LOGIN_ALLOW_PRIVATE_ISSUER` | restart | no | **sign-in+5 min** | Never settable from the console (FIX-2269): the owner's own config only. A key by which the console could widen its own reach. |
| `console.trusted_proxies` | Reverse proxies whose forwarded address counts. | (unset) | `CIRAK_CONSOLE_TRUSTED_PROXIES` | restart | no | **sign-in+5 min** | A listed proxy chooses the client address the failure count uses. |
| `console.password_dir` | 0700 directory of the password sign-in. | (unset) | `CIRAK_CONSOLE_PASSWORD_DIR` | restart | no | **sign-in+5 min** |  |
| `console.login_state_file` | File that holds the provider state and the reset mark. | (unset) | `CIRAK_CONSOLE_LOGIN_STATE_FILE` | restart | no | **sign-in+5 min** |  |
| `console.agent_workspaces` | Agent workspaces the console shows (JSON). | (unset) | `CIRAK_CONSOLE_AGENT_WORKSPACES` | restart | no | **free** | Display. |
| `console.code_url` | The "Open in VS Code" link target (https). | (unset) | `CIRAK_CONSOLE_CODE_URL` | restart | no | **sign-in+5 min** | A link the console hands out. |
| `console.code_hosts` | Hosts the VS Code link may point to. | (unset) | `CIRAK_CONSOLE_CODE_HOSTS` | restart | no | **sign-in+5 min** | A longer list widens where the link goes. |
| `machines.listen` | Loopback listener for machines. | (unset) | `CIRAK_MACHINES_LISTEN` | restart | no | **sign-in+5 min** |  |
| `machines.registry_file` | File of the machines let in. | (unset) | `CIRAK_MACHINES_REGISTRY_FILE` | restart | no | **sign-in+5 min** | Names who is let in. |
| `machines.server_key_file` | Machines pairing server key path. | (unset) | `CIRAK_MACHINES_SERVER_KEY_FILE` | restart | no | **sign-in+5 min** |  |
| `machines.host` | Host name machines are told to use. | (unset) | `CIRAK_MACHINES_HOST` | restart | no | **sign-in+5 min** |  |
| `machines.pair_socket` | Pairing socket path. | (unset) | `CIRAK_MACHINES_PAIR_SOCKET` | restart | no | **sign-in+5 min** |  |
| `server.role` | main or node. | `main` | `CIRAK_ROLE` | restart | no | **sign-in+5 min** | Changes what the process is. |
| `node.listen` | Listener of a node. | `127.0.0.1:8080` | `CIRAK_NODE_LISTEN` | restart | no | **sign-in+5 min** |  |
| `node.state_dir` | State directory of a node. | (unset) | `CIRAK_NODE_STATE_DIR` | restart | no | **sign-in+5 min** |  |
| `doctor.acknowledge` | Closed words the doctor prints as acknowledged. | (unset) | `CIRAK_DOCTOR_ACKNOWLEDGE` | restart | no | **free** | Only quiets a warning; never a refusal. |
| `projects.remote_allow` | GitHub organisations projects may be cloned from. | (unset) | `CIRAK_PROJECTS_REMOTE_ALLOW` | restart | no | **second yes** | More organisations = more projects. The first example of D199. |
| `projects.clone_root` | Where clones are made. | (unset) | `CIRAK_PROJECTS_CLONE_ROOT` | restart | no | **sign-in+5 min** | Folders agents may reach. |
| `projects.registry_dir` | Directory of the project registry. | (unset) | `CIRAK_PROJECTS_REGISTRY_DIR` | restart | no | **sign-in+5 min** | State path. |
| `projects.default_harnesses` | Harnesses a new project gets. | `opencode` | `CIRAK_PROJECTS_DEFAULT_HARNESSES` | restart | no | **second yes** | More harnesses = more agents. |
| `projects.credential_file` | Path of the read-only GitHub token. | (unset) | `CIRAK_PROJECTS_CREDENTIAL_FILE` | restart | no | **sign-in+5 min** | Where a secret lies. |
| `projects.max_projects` | Most projects (50). | `50` | `CIRAK_PROJECTS_MAX_PROJECTS` | restart | no | **second yes** | More widens; a lower value is free. |
| `projects.onboard_per_hour` | Most onboardings per hour (10). | `10` | `CIRAK_PROJECTS_ONBOARD_PER_HOUR` | restart | no | **second yes** | Higher widens. |
| `projects.credential_helper` | Path of the credential helper program. | (unset) | `CIRAK_PROJECTS_CREDENTIAL_HELPER` | restart | no | **sign-in+5 min** | Decides which program is run for git. |
| `projects.clone_max_bytes` | Largest clone (2 GiB). | `2147483648` | `CIRAK_PROJECTS_CLONE_MAX_BYTES` | restart | no | **second yes** | Higher widens. |
| `projects.clone_timeout_s` | Longest clone time (600 s). | `600` | `CIRAK_PROJECTS_CLONE_TIMEOUT_S` | restart | no | **second yes** | Higher widens. |
| `projects.trust_project_config` | Projects whose own agent config is trusted. | (unset) | `CIRAK_PROJECTS_TRUST_PROJECT_CONFIG` | restart | no | **second yes** | Trusting a project's config lets the repository set what its agents may do. |
| `publish.enabled` | Publishing of an agent branch (off). | `0` | `CIRAK_PUBLISH_ENABLED` | restart | switch (publish_switches.json) | **second yes** | Has its own console switch today (publish_switches.json); the key is the file's floor. |
| `publish.credential_file` | Path of the publish token (a separate, write token). | (unset) | `CIRAK_PUBLISH_CREDENTIAL_FILE` | restart | value written by form | **sign-in+5 min** | The console form writes the value there (D151). |
| `publish.credential_helper` | Credential helper program for publishing. | (unset) | `CIRAK_PUBLISH_CREDENTIAL_HELPER` | restart | no | **sign-in+5 min** |  |
| `publish.max_bundle_bytes` | Largest bundle (64 MiB). | `67108864` | `CIRAK_PUBLISH_MAX_BUNDLE_BYTES` | restart | no | **second yes** | Higher widens. |
| `publish.max_commits` | Most commits per publication (200). | `200` | `CIRAK_PUBLISH_MAX_COMMITS` | restart | no | **second yes** | Higher widens. |
| `publish.max_per_hour` | Most publications per hour (10). | `10` | `CIRAK_PUBLISH_MAX_PER_HOUR` | restart | no | **second yes** | Higher widens. |
| `publish.max_object_bytes` | Largest object (16 MiB). | `16777216` | `CIRAK_PUBLISH_MAX_OBJECT_BYTES` | restart | no | **second yes** | Higher widens. |
| `publish.accept_same_user` | Accepts publishing where the agent shares the Bridge's user. | `0` | `CIRAK_PUBLISH_ACCEPT_SAME_USER` | restart | no | **second yes** | Weakens a protection; also needs the two statements of D155/D156. |
| `publish.max_open_pull_requests` | Most open pull requests (10; 1 to 100). | `10` | `CIRAK_PUBLISH_MAX_OPEN_PULL_REQUESTS` | restart | no | **second yes** | Higher widens. |
| `limits.token_max_lifetime` | Longest life of a connector token (24h). | `24h` | `CIRAK_TOKEN_MAX_LIFETIME` | restart | no | **second yes** | Longer widens. |
| `limits.claude_max_turns` | Most turns of a Claude run (20). | `20` | `CIRAK_CLAUDE_MAX_TURNS` | restart | no | **second yes** | More widens. |
| `limits.claude_max_budget_usd` | Most dollars of a Claude run (unset). | (unset) | `CIRAK_CLAUDE_MAX_BUDGET_USD` | restart | no | **second yes** | More widens. |
| `limits.claude_run_max` | Longest Claude run (15m). | `15m` | `CIRAK_CLAUDE_RUN_MAX` | restart | no | **second yes** | Longer widens. |
| `limits.claude_worker_max_turns` | Most turns of a worker run (300). | `300` | `CIRAK_CLAUDE_WORKER_MAX_TURNS` | restart | no | **second yes** | More widens. |
| `limits.claude_worker_run_max` | Longest worker run (3h). | `3h` | `CIRAK_CLAUDE_WORKER_RUN_MAX` | restart | no | **second yes** | Longer widens. |
| `limits.claude_worker_max_budget_usd` | Most dollars of a worker run (unset). | (unset) | `CIRAK_CLAUDE_WORKER_MAX_BUDGET_USD` | restart | no | **second yes** | More widens. |
| `limits.claude_worker_min_free` | Free disk a worker run needs (4 GiB). | `4294967296` | `CIRAK_CLAUDE_WORKER_MIN_FREE` | restart | no | **free** | Raising only refuses more; lowering is second yes. |
| `liveness.no_progress_s` | Seconds without progress before a run is called stalled (120). | `120` | `CIRAK_LIVENESS_NO_PROGRESS_S` | restart | no | **free** | Taste; the code keeps bounds. |
| `liveness.tool_long_s` | Seconds a tool may run before it is called long (600). | `600` | `CIRAK_LIVENESS_TOOL_LONG_S` | restart | no | **free** | Taste. |
| `liveness.monitor_max_s` | How long the monitor follows a run past the 5 minute window (7200); a run that shows no sign of life for `liveness.no_progress_s`, in three looks or more in a row, is given up earlier (one bad look never ends it). | `7200` | `CIRAK_LIVENESS_MONITOR_MAX_S` | restart | no | **free** | Taste. |

## 2. Settings that are not schema keys

The schema keys name files; the files hold more settings. They are read when they are loaded, and the console already changes some of them.

| What | Where it lies | Holds (read from the code) | Console today | Class I propose |
| --- | --- | --- | --- | --- |
| Lifecycle config | `lifecycle.config_file` | `roots[]` (path, modes, max_sessions, max_depth, existing_tools, template) and the rates and ages: `create_per_hour` (10), `archive_per_hour` (10), `max_total_sessions` (50), `delete_per_hour` (20), `delete_min_archived_hours`, `delete_unsafe_no_archive_wait`, `auto_archive_idle_days` (0, off), `idle_stop_minutes` (60), `dormant_after_days` (0), `delete_after_days` (0), `max_workspaces` (24; 8 before ROOM, D222), `workspace_create_per_hour` (5), `workspace_start_per_hour` (20), `artifact_max_bytes` (2 GiB) | no | a `roots[]` entry: **sign-in + 5 min** (it is `acl.roots` by another name, and the floor applies); a rate or a cap: **free** to lower, **second yes** to raise; `delete_unsafe_no_archive_wait`: **sign-in + 5 min** (it turns a protection off) |
| Workspace templates | `workspace.templates_file` | per template: image, harnesses, cpus, memory, pids, disk, `limits` (ceilings and `max_runs`), egress, secrets, registries, toolchain, apps, `rights` (read or work), profile, lifecycle | no | `image`, `rights`, `egress`, `secrets`, `registries`, `apps`: **sign-in + 5 min**; a limit or a ceiling: as the lifecycle rates |
| Project registry | `projects.registry_dir` | the projects, their limits | yes: onboard a project, set its limits (`projects` and limits routes), with the allowlist and caps as the bound | stays as it is |
| Publish switches | `publish_switches.json` in the registry dir | the operator's switch and one per project, off until a person turns them on (D151) | yes (PUB-3) | stays as it is |
| Harness profiles | `<workspace.state_dir>/profiles` | non-secret fields; secrets are write-only 0600 files | yes (HP1) | stays as it is |
| Login state | `console.login_state_file` | the provider's state (draft, tested, on), the reset mark, the linked subjects | yes, from a session of the proxy path with a one-time shell code (ADR-031 A4 section 11); `on` and `link` from a session of the provider's own login answer `stepup` (not built) | stays; the step-up of section 6 closes the second case |
| Provider settings | `console.login_settings_file` (+ `<it>.secret`) | issuer, client id, secret (write-only), identities | yes (L2b-3), same proof | stays |
| Extension approval | the extensions store | the observed extension set a worker may load | yes, `POST /workers/{name}/extensions/approve` | stays |

## 3. The floor of D200 (8)

> D200 (8): no folder that holds Cirak's own keys, settings or state, or the system's, can be given to agents, by nobody.

### 3.1 What the floor holds

A path **R** given to agents is refused when R, after resolving every symlink, **is, contains, or lies inside** any of the following. "Given to agents" means every key that makes a folder reachable: `acl.roots`, the `roots[]` of the lifecycle config, `harness.claude.path`, `harness.claude.worker_roots`, `projects.clone_root`, and any path a template mounts.

1. **Cirak's own keys and secrets.** The files named by `token.file`, `server.tls.key_file`, `harness.opencode.password_file`, `console.tls_key`, `console.gate_secret_file`, `machines.server_key_file`, `projects.credential_file`, `projects.credential_helper`, `publish.credential_file`, `publish.credential_helper`, `auth.oauth_store`, every `credential_file` of `workspace.own_registries`, every `<it>.secret` of the provider settings, the secret files of the harness profiles, and `console.password_dir`; the directory of each file is held as well when the file's mode does not already close it.
2. **Cirak's own settings.** The operator's config file and its directory (`CIRAK_CONFIG`, `--config`, `/etc/cirak`, `$XDG_CONFIG_HOME/cirak`), the new overlay file and its directory, `lifecycle.config_file`, `workspace.templates_file`, `console.login_settings_file`, `console.login_state_file`, `machines.registry_file`.
3. **Cirak's own state and sockets.** `workspace.state_dir`, `workspace.artifact_dir`, `workspace.apps_dir`, `node.state_dir`, `projects.registry_dir`, `writer.lock_dir`, `overlay.dir`, `harness.claude.history_dir` and the history store, the directory of every socket (`writer.admin_socket`, `dashboard.socket`, the seven `console.*_socket` keys, `machines.pair_socket`), `$XDG_RUNTIME_DIR` and `$XDG_STATE_HOME/cirak`.
4. **The system's.** `/` itself, `/proc`, `/sys`, `/dev`, `/boot`, `/etc`, `/usr`, `/bin`, `/sbin`, `/lib*`, `/var/lib` of the service manager, the Docker socket's directory (`workspace.docker.host`), `/run` and the systemd unit directories (`/etc/systemd`, `~/.config/systemd`), and the home directories' `.claude` and `.config/anthropic`.
5. **Not a path but a key.** No key that carries a *place of a key or of state* may be changed so that its value falls into a folder given to agents either: the check is made on the **merged** result, both ways round (moving `token.file` into a root is refused just as adding that root is).

The check runs in three places so that a hand-edited file cannot get round it: in the console before a change is written, in `cirak config check`, and at every start (a start that finds a violation refuses, naming the key and the closed reason, never a value).

### 3.2 What exists today

This is what I found; it is **not** that floor, and the gap is DQ-SETTINGS-4.

- `claudeDenyList` (`cmd/cirak/claudesingle.go:634`) builds a list of protected paths for **single_user Claude only**: `~/.claude`, `~/.config/anthropic`, `/proc`, `/sys`, `$XDG_RUNTIME_DIR`, `$XDG_STATE_HOME/cirak`, `$XDG_CONFIG_HOME/cirak`, `harness.claude.deny_paths`, the directory of the config file, of the token, TLS pair, OpenCode password file, sessions file, admin socket and four console sockets, the profile store, the history store, the lock dir, the overlay dir, the projects and publish credential files, the OpenCode unit's secret sources. It protects a harness mode; it does not refuse a root.
- `NewLifecycleRoots` (`internal/security/lifecycle_root.go:41`) and the lifecycle config check (`internal/lifecycle/config.go`) refuse a root that is not absolute, not clean or canonical, `/`, missing, not a directory, owned by neither the service user nor root, or that overlaps another root.
- `addRoots` (`internal/security/policy.go:36`) needs an absolute directory after symlinks.
- I **found no check** that refuses a root that contains the state directory, the config directory or a key file, for `acl.roots`, lifecycle roots or `projects.clone_root`. I looked at those four files and grepped for it; I did not read every path that takes a folder (templates' mounts, `harness.claude.worker_roots`), so "none exists" is not proven for those.

## 4. What the settings are today: precedence and guards

From ADR-027 section 1.2 and the schema:

- Order, highest first: flag, environment (`CIRAK_*`, then legacy `BRIDGE_*`; `OPENCODE_*` as they are), config file, default. Precedence is per key.
- **Every key except `harness.claude.lang` is guarded**: an environment value that differs from the file's value is a **start refusal**; equal values pass with one warning. Lists replace, never merge.
- The file must pass file rules (mode, owner, no symlink, no group or world writable directory). The discovered `/etc/cirak/config.json` is not skipped on EACCES.
- Consequence for the console: a key that a systemd drop-in sets in the environment **cannot be changed** by any file the Bridge merges (the differing pair refuses the start). `config check` would catch it, but the page should say "set by the environment, change it where it is set" instead of letting the owner find out at the restart. The maintainer's `cirak-28.sh` is the deployment I know of that does this by hand (test, put in place, restart, put back); I did not read it, it is the desk's and not in the repository.

## 5. The write path of the console, its second factor and the audit line, as they are today

**The path.** Browser → the console gate (`cirak console serve`, forward-auth through a proxy, or its own OIDC login) → one **dedicated Unix socket per concern** → a handler in the Bridge. The sockets are `console.projects_socket`, `workers_socket`, `workspaces_socket`, `profiles_socket`, `extensions_socket`, `login_socket`. Each socket has a 0700 directory and 0600 file owned by the service user, serves a closed list of templates (for instance the workspaces socket has four, "and nothing else"), answers closed words, and (for the projects socket, which I read) is not opened in a read-only process. No MCP tool reaches them, and the single_user Claude deny list names their directories. `worker add` is the one that edits the config file (`cirak worker add`'s flow, `--no-wait --no-restart`): it answers 202 "restart pending", the restart goes through the normal restart path, and `Resume` at the next start runs the health check and **rolls the config back** when it fails (`cmd/cirak/workersocket.go`). That is the only automatic put-back in the code today; it covers a Bridge that starts and is unhealthy, not one that does not start (nobody runs `Resume`).

**The second factor.**
- *Proxy path* (GitHub or any forward-auth identity): a request proves no fresh login. A sensitive change needs a **one-time code from a shell** (`cirak console login code`: 80 random bits, ten minutes, replaced by the next, only its hash kept, spent in the write that uses it) (ADR-031 A4 section 11).
- *Own OIDC login*: a **step-up** exists (L3, ADR-031 A4 section 14): a fresh login at the provider (`prompt=login`, `max_age`, an `auth_time` within about a minute of the callback, newer than the moment the step-up began), the same `(iss, sub)` as the session, bound to the browser that asked, single use, ten minutes (`stepUpTTL`). It is built **for the Approve** of ADR-039 only. For `on` and `link` of the login state a session of the provider's own login still answers `stepup` (refused).
- *Password sign-in from a setup code* (ADR-031 A5): exists for first sign-in; `console.trusted_proxies` keeps the failure count right behind a proxy.
- A provider that does not state `auth_time`, `max_age` or `prompt=login` is refused for step-up (fail closed); **Shyntr is such a provider until a real instance shows them** (ADR-031 A4 section 2 and 5).

**The audit line.** The gate writes one `console_access` line per request (`internal/console/journal.go`): operator, matched route template (never the raw URL), outcome, closed reason, `session_id` for a session route, `via`. No header, query, body or prompt byte. Each socket writes its own closed line (who, what, closed outcome and reason) and several of them say "never a path". The dashboard's audit ring keeps only four events (`guard_release`, `prompt_submission`, `interrupt`, `session_create`), so a settings change would not show there unless that list is amended. **D200 (6) needs more than this:** old and new value. A path is a value, so the "never a path" rule of those lines is the one that has to give way for settings (DQ-SETTINGS-5). A URL can carry userinfo or a query (schema `URL: true`): its value is logged with both removed.

## 6. What the maintainer needs for a fresh sign-in

Today `console.login` is `proxy` (his oauth2 proxy). D200 (1): a change needs a fresh sign-in at the provider **or the own password**, "not only the open session"; the proxy's header alone is not one; with no sign-in of its own the console **refuses** and says what to set up first.

He needs **one** of these two:

1. **The console's own OIDC login beside the proxy** (`console.login=both`, `console.login_providers` or the settings file written from the console). The provider must pass the checklist of ADR-031 A4 section 5 for step-up (rows 2 and 5: `prompt=login`, `max_age`, `auth_time` in the ID token), his `identities` must list him, and the provider must be reachable from the console host. For a private issuer address the operator's own config needs `console.login_allow_private_issuer` (never settable from the console). The code of the step-up exists (L3) but is built for the Approve; a **settings step-up route** is new work. I did not contact his Keycloak, and a provider's real behaviour is not verified here.
2. **The own password** (ADR-031 A5, a password set from a setup code, `console.password_dir` 0700, never beside a provider): needs `console.trusted_proxies` naming his proxy so the failure budget is right. Whether "the password again" counts as the fresh sign-in of D200 (1) is stated by D200 itself ("or the own password"); the route that asks it again for a settings change is new.

Everything else (the second yes, the 5 minutes, the audit) is on the Bridge side and independent of how he signs in.

## 7. Proposal: where the changes are kept, who wins, how they are checked, how the restart waits, how the old state returns

### 7.1 Three ways

**A. An overlay of its own (recommended).** `config.overlay.json`, 0600, in a 0700 directory of the Bridge's state (outside every root; held by the floor), written only by the Bridge's settings socket (a new dedicated socket like the others), atomically. The Bridge merges `flag > environment > overlay > operator file > default`, per key. The operator's file is **never rewritten**. The overlay may carry **only keys of a closed list in the code** (the classes of section 1, without the floor); any other key in it is a start refusal (so a hand-edited overlay cannot carry what the console may not). The merged result goes through the same parser as today.
   - Pro: the operator's file keeps its comments, its owner and its mode (root-owned `/etc/cirak/config.json` stays root's); put-back is "restore the previous overlay", a single small file; `config check` can name the source of every key (`overlay`).
   - Con: a second place a value can come from; an environment-pinned key cannot be changed (section 4).

**B. Rewrite the operator's file** (what `worker add` does, with a backup named by the second). Simple, one source. Con: the file may be root's (the Bridge cannot write it) or hand-kept; comments are lost; a bad write damages the operator's own file; fails the "never rewriting" wish. Not recommended.

**C. A drop-in or environment.** Needs root or the unit manager, and an environment value that differs from the file is a start refusal. Not possible without touching systemd. Not recommended.

### 7.2 Who wins

In A: the **overlay wins over the operator's file** for the keys of the closed list. Reason: otherwise the console is a form that silently does nothing. The operator keeps control by (a) the closed list, (b) the environment, which outranks both, (c) an optional `console.locked_keys` list in his file that the overlay may not touch (DQ-SETTINGS-2). `cirak config check --print-effective` shows the source of each key and marks overlay-changed keys, so the operator sees what the console changed.

### 7.3 Checking before it counts

1. The page builds the candidate (overlay + the change), says in plain words **what it opens** (D200 (3)): for a widening key, the old and new value and the reach it adds, in the sentence the class table's "why" supplies.
2. The Bridge runs the **merged** result through `cirak config check` in a child process with the Bridge's own environment (so environment pins show) and through the floor of section 3. A refusal gives the closed reason and the key, never a value.
3. Only then the overlay is written, as `overlay.next`, with the previous overlay kept as `overlay.prev` and a record `pending.json` (old, new, time, who, the deadline).
4. The owner needs: owner only (never Chat, an agent or a machine; the socket is not reachable by MCP and the deny list names its directory), the second yes for a widening key, and the fresh sign-in (section 6) for the sign-in+5 min class. The fresh sign-in is spent once and bound to the request, as the L3 step-up is.

### 7.4 How a restart waits for the working agents

Today: `cirak restart` stops "through the restart guard": it refuses while an execution is in flight (admin socket) and says `--force` is the operator's override. The console must not use `--force`. Proposal: the change is **applied when idle**: the page shows "waiting for N agents"; new executions and new sessions are refused with a closed word (`restart_pending`) so the wait ends; the owner can **cancel** (the pending record is dropped, the overlay is not swapped) or **apply now** (a second yes: it interrupts through the existing guard release, not a kill). A bounded wait (default 30 minutes) after which the change is **not** applied and the owner is told. An unresolved run holding a guard (`unresolvedHelp`) is never forced. This is DQ-free except the length of the wait, which I propose as a number the owner sees and may change.

### 7.5 How the old state comes back by itself

Two failure cases need two answers, and the code today covers only the second (`worker add`'s `Resume`):

1. **The new start is refused** (a bad key, a violated floor, a pin): the process never runs, so nothing inside it can put anything back. This needs something that runs **before** the Bridge: `ExecStartPre` of the unit runs `cirak config check` on the merged result and, on a refusal, swaps `overlay.prev` back and records `rolled_back: start_refused`. This is the case `cirak-28.sh` handles by hand. It needs a change of the unit (installer work, `cirak init` / `service`), which I did not do and may not do here.
2. **The Bridge starts but is not right** (unreachable console after `console.listen`, a broken socket): the Bridge starts the 5-minute clock of D200 (5) when it starts with a `pending.json`; the owner presses **keep** in the console (the console must be reachable: that is the point of the test) or the health checks of the doctor and the owner's keep do not arrive and the Bridge swaps the previous overlay in and asks for its own restart through the same guard.
3. **The Bridge starts and then crashes in a loop**: neither of the above ends it. A third piece, outside the Bridge, is needed: a systemd timer or path unit (`cirak-config-watchdog`) that, past the deadline with `pending.json` still there, restores `overlay.prev` and restarts. I recommend it as the second slice, not the first.

What "it still works" means: **the owner's keep, after a console that opened with the new settings** is the only test that catches a lockout, so I recommend it, with the doctor's checks as a precondition (a failed check rolls back at once, without waiting for the five minutes). DQ-SETTINGS-1.

### 7.6 Slices (a suggestion, not a plan to execute here)

1. The closed key list and the classes in code (this table as data; a test that every schema key has a class, so a new key cannot arrive unclassified), `config check --print-effective` with the overlay source. No console yet.
2. The floor (section 3) as a function, used by `config check` and by the start, RED first with the 11 or so path families of 3.1 and symlink and `..` cases.
3. The overlay merge and the `ExecStartPre` put-back (section 7.5 case 1).
4. The settings socket, the console page for the **free** class, the audit event `config_change` with old and new value.
5. The second yes and the idle restart (7.4), the **second yes** class.
6. The settings step-up route and the sign-in+5 min class with the 5-minute keep (7.5 case 2), then the watchdog (case 3).

## 8. DESIGN-QUESTIONs for the maintainer

- **DQ-SETTINGS-1.** What is "it still works" after the restart? (a, recommended) the owner presses **keep** in the console within 5 minutes, and a failed doctor check rolls back at once; (b) the doctor's checks alone, no button. (b) cannot see a lockout of the console itself.
- **DQ-SETTINGS-2.** Does the overlay win over **every** key of the operator's file for the keys the console may change (recommended, plus the optional `console.locked_keys` list in the operator's file for what he wants to keep), or may the operator's file always win for a key it sets (then the console form shows that key as "set in the file")?
- **DQ-SETTINGS-3.** Four keys are inside D200's rule but each lets someone widen their own reach: `harness.claude.mode` (`single_user` gives the agent the Bridge's own uid), `console.login_allow_private_issuer`, `console.trusted_proxies` and `console.allowed_identities` (who may sign in). My table makes the first, third and fourth **sign-in + 5 min** and keeps `console.login_allow_private_issuer` out of the console altogether (as FIX-2269 decided, "never a provider typed in the console"). Agree, or do you want the first and the fourth server-only too?
- **DQ-SETTINGS-4.** The floor of section 3.1 is wider than the deny list that exists today (3.2), and it applies **at every start**, so an existing deployment whose root already contains, for instance, its own config directory would stop starting. Do you want it as a start refusal (recommended, with `config check` telling beforehand), or as a refusal only for a change made in the console and a warning at start for what exists?
- **DQ-SETTINGS-5.** D200 (6) puts old and new value into the audit. Several audit lines today say "never a path". For settings a path is the value. May a `config_change` line carry the **path values** and the non-secret values (with a URL's userinfo and query removed), and show a secret only as set or unset and its place as the new path? (recommended: yes.)

## 9. Not done, not verified

- No code, no test; the class of each key is my reading, not a decision (the maintainer decides, section 8).
- No live Bridge, console, proxy or provider was contacted; `cirak-28.sh` was not read (not in the repository); the maintainer's present unit and environment were not read.
- "No reload" is from a search for `SIGHUP` and for per-call config reads, not from a proof that no key is ever re-read.
- The list of folder-taking keys of 3.1 is from the schema; template mount paths and `harness.claude.worker_roots` checks were not read.
- The `F-*` screens of PR #2658 were not read.
