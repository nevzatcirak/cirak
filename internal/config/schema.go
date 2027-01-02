// Package config is the one configuration file of Cirak (ADR-027 section 1): the closed schema, the strict
// parser, the rules for the file itself, and the precedence of flag, environment, file and default. It reads
// no environment variable and starts nothing: the caller injects the environment, so every rule is testable
// with fakes.
//
// The file only replaces the INPUT surface. Every value ends up as the environment string the runtime
// validators of cmd/cirak already read, so those validators are reused, never copied (ADR-027 section 1.5).
package config

import (
	"os"
	"strings"
)

// Kind is the JSON type of a key.
type Kind int

const (
	// String is a JSON string. Durations, enums and RFC 3339 times are strings whose meaning the runtime
	// validators check.
	String Kind = iota
	// Bool is a JSON boolean; its environment form is "1" or "0".
	Bool
	// Int is a JSON integer; its environment form is the decimal.
	Int
	// List is a JSON array of strings.
	List
)

// ListForm is how a list becomes the environment string the runtime reads.
type ListForm int

const (
	// PathList joins with the OS path-list separator (CIRAK_ALLOWED_ROOTS).
	PathList ListForm = iota
	// Comma joins with "," (CIRAK_ALLOWED_SESSIONS).
	Comma
	// JSONArray is a JSON array of strings (CIRAK_DASHBOARD_REDACT_EXTRA).
	JSONArray
)

// Key is one row of the schema of ADR-027 section 1.3.
type Key struct {
	Path string // "server.tls.cert_file"
	Env  string // the canonical environment name the runtime reads
	Kind Kind
	List ListForm
	// Guarded is true for every key except the display-only harness.claude.lang: a differing environment/file
	// pair is a startup refusal (section 1.2, P2-A).
	Guarded bool
	// Secret marks a file reference or a credential name: output shows it as set/unset, never as a value.
	Secret bool
	// AbsPath marks a key whose non-empty value must be an absolute, clean path.
	AbsPath bool
	// URL marks a key whose value is a URL or an origin: it can carry credentials (userinfo, a query), so the
	// effective listing never prints it as written (see Describe).
	URL bool
	// Default is documentation only (print-effective); the runtime applies its own default.
	Default string
}

// Keys is the schema, in the order of ADR-027 section 1.3.
var Keys = []Key{
	{Path: "server.listen", Env: "CIRAK_LISTEN", Guarded: true, Default: "127.0.0.1:8080"},
	{Path: "server.read_only", Env: "CIRAK_READ_ONLY", Kind: Bool, Guarded: true, Default: "0"},
	{Path: "server.public_origin", Env: "CIRAK_PUBLIC_ORIGIN", Guarded: true, URL: true},
	{Path: "server.principal", Env: "CIRAK_PRINCIPAL", Guarded: true},
	{Path: "server.tls.cert_file", Env: "CIRAK_TLS_CERT", Guarded: true, AbsPath: true},
	{Path: "server.tls.key_file", Env: "CIRAK_TLS_KEY", Guarded: true, Secret: true, AbsPath: true},
	{Path: "auth.mode", Env: "CIRAK_AUTH_MODE", Guarded: true, Default: "bearer"},      // ADR-039 S0: bearer | both | oauth
	{Path: "auth.oauth_store", Env: "CIRAK_OAUTH_STORE", Guarded: true, AbsPath: true}, // ADR-039 S2: the grant store file (both and oauth modes)
	{Path: "token.file", Env: "CIRAK_TOKEN_FILE", Guarded: true, Secret: true, AbsPath: true},
	{Path: "token.credential", Env: "CIRAK_TOKEN_CREDENTIAL", Guarded: true, Secret: true},
	{Path: "token.expires", Env: "CIRAK_TOKEN_EXPIRES", Guarded: true},
	{Path: "harness.opencode.url", Env: "OPENCODE_URL", Guarded: true, URL: true, Default: "http://127.0.0.1:4096"},
	{Path: "harness.opencode.username", Env: "OPENCODE_SERVER_USERNAME", Guarded: true},
	{Path: "harness.opencode.password_file", Env: "OPENCODE_SERVER_PASSWORD_FILE", Guarded: true, Secret: true, AbsPath: true},
	{Path: "harness.opencode.password_credential", Env: "CIRAK_OPENCODE_PASSWORD_CREDENTIAL", Guarded: true, Secret: true},
	{Path: "harness.opencode.models", Env: "CIRAK_OPENCODE_MODELS", Kind: List, List: Comma, Guarded: true},
	{Path: "harness.opencode.agents", Env: "CIRAK_OPENCODE_AGENTS", Kind: List, List: Comma, Guarded: true},
	{Path: "harness.opencode.agent_permissions", Env: "CIRAK_OPENCODE_AGENT_PERMISSIONS", Guarded: true},
	{Path: "harness.claude.models", Env: "CIRAK_CLAUDE_MODELS", Kind: List, List: Comma, Guarded: true},
	{Path: "harness.claude.command", Env: "CIRAK_CLAUDE_COMMAND", Guarded: true, AbsPath: true},
	{Path: "harness.claude.sessions_file", Env: "CIRAK_CLAUDE_SESSIONS", Guarded: true, AbsPath: true},
	{Path: "harness.claude.versions", Env: "CIRAK_CLAUDE_VERSIONS", Guarded: true},
	{Path: "harness.claude.history_dir", Env: "CIRAK_CLAUDE_HISTORY_DIR", Guarded: true, AbsPath: true},
	{Path: "harness.claude.home", Env: "CIRAK_CLAUDE_HOME", Guarded: true, AbsPath: true},
	{Path: "harness.claude.model", Env: "CIRAK_CLAUDE_MODEL", Guarded: true},
	{Path: "harness.claude.lang", Env: "CIRAK_CLAUDE_LANG", Guarded: false, Default: "C.UTF-8"},
	// ADR-021 A1 section 6 (D41, D44): the single-user Claude Code mode. mode is "two_user" (the value of an absent
	// key) or "single_user"; path and deny_paths are lists of absolute directories or paths, joined with the OS
	// path-list separator like acl.roots. All three are Guarded like their neighbours.
	{Path: "harness.claude.mode", Env: "CIRAK_CLAUDE_MODE", Guarded: true, Default: "two_user"},
	{Path: "harness.claude.path", Env: "CIRAK_CLAUDE_PATH", Kind: List, List: PathList, Guarded: true, AbsPath: true},
	{Path: "harness.claude.deny_paths", Env: "CIRAK_CLAUDE_DENY_PATHS", Kind: List, List: PathList, Guarded: true, AbsPath: true},
	// ADR-035 section 3.1 (D61): the worker profile. worker_roots is a path list like acl.roots; worker_egress a comma list of
	// exact host names. Absent worker_roots means no worker profile at all.
	{Path: "harness.claude.worker_roots", Env: "CIRAK_CLAUDE_WORKER_ROOTS", Kind: List, List: PathList, Guarded: true, AbsPath: true},
	{Path: "harness.claude.worker_egress", Env: "CIRAK_CLAUDE_WORKER_EGRESS", Kind: List, List: Comma, Guarded: true},
	// D81: the account's synced plugins and claude.ai connectors in worker sessions, under an approved set; the connector display names that never load
	// (the Cirak connector is always denied and is not in this list).
	{Path: "harness.claude.worker_account_extensions", Env: "CIRAK_CLAUDE_WORKER_ACCOUNT_EXTENSIONS", Kind: Bool, Guarded: true, Default: "0"},
	{Path: "harness.claude.worker_mcp_deny", Env: "CIRAK_CLAUDE_WORKER_MCP_DENY", Kind: List, List: Comma, Guarded: true, Default: "Indeed,ZipRecruiter,Expedia,Kiwi.com,lastminute.com,Windsor.ai,Remesh,Metaview,Crossbeam"},
	{Path: "acl.roots", Env: "CIRAK_ALLOWED_ROOTS", Kind: List, List: PathList, Guarded: true, AbsPath: true},
	{Path: "acl.sessions", Env: "CIRAK_ALLOWED_SESSIONS", Kind: List, List: Comma, Guarded: true},
	{Path: "writer.lock_dir", Env: "CIRAK_WRITER_LOCK_DIR", Guarded: true, AbsPath: true},
	{Path: "writer.admin_socket", Env: "CIRAK_ADMIN_SOCKET", Guarded: true, AbsPath: true},
	{Path: "lifecycle.config_file", Env: "CIRAK_LIFECYCLE_CONFIG", Guarded: true, AbsPath: true},
	{Path: "overlay.dir", Env: "CIRAK_OVERLAY_DIR", Guarded: true, AbsPath: true},
	// SETTINGS-S1 (3/3, D202): the folder of the console's own settings file (the overlay), 0700, in the Bridge's state; absent means no overlay and the console may not change settings.
	{Path: "settings.dir", Env: "CIRAK_SETTINGS_DIR", Guarded: true, AbsPath: true},
	// D202 DQ-SETTINGS-2: keys of the operator's own that the overlay may not carry; only the operator's file or environment sets it.
	{Path: "console.locked_keys", Env: "CIRAK_CONSOLE_LOCKED_KEYS", Kind: List, List: Comma, Guarded: true},
	// ADR-038 W1 (section 6.6): the workspace provider. Absent means the host provider; docker needs the four others.
	{Path: "workspace.provider", Env: "CIRAK_WORKSPACE_PROVIDER", Guarded: true, Default: "host"},
	{Path: "workspace.templates_file", Env: "CIRAK_WORKSPACE_TEMPLATES_FILE", Guarded: true, AbsPath: true},
	{Path: "workspace.state_dir", Env: "CIRAK_WORKSPACE_STATE_DIR", Guarded: true, AbsPath: true},
	{Path: "workspace.artifact_dir", Env: "CIRAK_WORKSPACE_ARTIFACT_DIR", Guarded: true, AbsPath: true},
	{Path: "workspace.docker.host", Env: "CIRAK_WORKSPACE_DOCKER_HOST", Guarded: true},
	{Path: "workspace.docker.state_volume", Env: "CIRAK_WORKSPACE_DOCKER_STATE_VOLUME", Guarded: true},      // DOCKER-1b (ADR-038 A17 2.2a): volume mode, the named volume that holds the state tree
	{Path: "workspace.docker.apps_volume", Env: "CIRAK_WORKSPACE_DOCKER_APPS_VOLUME", Guarded: true},        // DOCKER-1b: the named volume that holds Cirak's parts
	{Path: "workspace.docker.uid_map", Env: "CIRAK_WORKSPACE_DOCKER_UID_MAP", Guarded: true},                // D256: the daemon's user map as the operator states it (Cirak in a container cannot read it from /proc)
	{Path: "workspace.docker.daemon_uid", Env: "CIRAK_WORKSPACE_DOCKER_DAEMON_UID", Guarded: true},          // D189: the daemon's uid is the operator's word (filtered mode)
	{Path: "workspace.docker.mode", Env: "CIRAK_WORKSPACE_DOCKER_MODE", Guarded: true, Default: "rootless"}, // DOCKER-1 DF-2 (ADR-038 A17 2.4): rootless, or filtered (the socket is a filter's)
	{Path: "workspace.apps_dir", Env: "CIRAK_WORKSPACE_APPS_DIR", Guarded: true, AbsPath: true},
	{Path: "workspace.egress_proxy_image", Env: "CIRAK_WORKSPACE_EGRESS_PROXY_IMAGE", Guarded: true}, // D106: the egress proxy's image, name@sha256:<64 hex> (public: not a secret)
	// K8S-6 (ADR-038 A16): the kubernetes provider. The parts image (name@sha256:<64 hex>, public) is required with it; the API server and its token are the pod's service account, never a key.
	{Path: "workspace.kubernetes.parts_image", Env: "CIRAK_WORKSPACE_KUBERNETES_PARTS_IMAGE", Guarded: true},
	{Path: "workspace.kubernetes.parts_copy", Env: "CIRAK_WORKSPACE_KUBERNETES_PARTS_COPY", Kind: Bool, Guarded: true, Default: "0"},
	{Path: "workspace.kubernetes.storage_class", Env: "CIRAK_WORKSPACE_KUBERNETES_STORAGE_CLASS", Guarded: true},
	{Path: "workspace.kubernetes.runtime_class", Env: "CIRAK_WORKSPACE_KUBERNETES_RUNTIME_CLASS", Guarded: true},
	// ADR-022 A1 WP1 (D117): the template of a workspace that Chat binds to a cloned project. Unset in the product: Chat then opens only projects that are already bound.
	{Path: "workspace.default_template", Env: "CIRAK_WORKSPACE_DEFAULT_TEMPLATE", Guarded: true},
	// ADR-038 A1 CS2: lets the editor of a workspace be reached (code-server started on the first connection, reached through the wrapper's relay exec). Off by default.
	{Path: "workspace.code_server_exec_relay", Env: "CIRAK_WORKSPACE_CODE_SERVER_EXEC_RELAY", Kind: Bool, Guarded: true, Default: "0"},
	{Path: "workspace.opencode_in_workspaces", Env: "CIRAK_WORKSPACE_OPENCODE_IN_WORKSPACES", Kind: Bool, Guarded: true, Default: "0"}, // OC-C1 (ADR-038 A19 part 3): OpenCode runs in a workspace's container
	{Path: "workspace.start_min_free_gib", Env: "CIRAK_WORKSPACE_START_MIN_FREE_GIB", Kind: Int, Guarded: true},                        // START-SPACE (ADR-038 7.6, task #2505): the free space a Start of an existing workspace needs, 1 to 64 GiB; unset: 2
	{Path: "workspace.host_disk_gib", Env: "CIRAK_WORKSPACE_HOST_DISK_GIB", Kind: Int, Guarded: true},                                  // SPLIT-1 (ADR-022 A2 5.4): the most the disk_gib of the workspaces that are not deleted may add up to; unset = the state directory's file system size less 10 GiB
	{Path: "workspace.host_memory_mib", Env: "CIRAK_WORKSPACE_HOST_MEMORY_MIB", Kind: Int, Guarded: true},                              // LIMITS-1 (ADR-022 A2 5.4): the most the memory limits of the running workspaces may add up to; unset = three quarters of the host's memory, read at start-up
	// SECRETS-KEY (D98): opens the secrets gate of ADR-038 A2 section 5 for the docker provider. Off by default; turn it on only after the two probes of the W7 runbook.
	{Path: "workspace.profile_secrets", Env: "CIRAK_WORKSPACE_PROFILE_SECRETS", Kind: Bool, Guarded: true, Default: "0"},
	// ADR-038 A1 RG1: the global registry allowlist (hosts) and the operator's own registries (a JSON array of {host, credential_file}; a credential is only a file reference).
	{Path: "workspace.registry_allow", Env: "CIRAK_WORKSPACE_REGISTRY_ALLOW", Kind: List, List: Comma, Guarded: true},
	{Path: "workspace.own_registries", Env: "CIRAK_WORKSPACE_OWN_REGISTRIES", Guarded: true},
	{Path: "permission.relay", Env: "CIRAK_PERMISSION_RELAY", Guarded: true, Default: "reject_only"},
	{Path: "permission.incarnation", Env: "CIRAK_PERMISSION_INCARNATION", Guarded: true, Default: "off"},
	{Path: "dashboard.socket", Env: "CIRAK_DASHBOARD_SOCKET", Guarded: true, AbsPath: true},
	{Path: "dashboard.addr", Env: "CIRAK_DASHBOARD_ADDR", Guarded: true},
	{Path: "dashboard.redact_extra", Env: "CIRAK_DASHBOARD_REDACT_EXTRA", Kind: List, List: JSONArray, Guarded: true},
	// ADR-031 S1 (D43, D44): the console gate (`cirak console serve`). Secrets are only ever file references; the
	// allowlist is a JSON array text like harness.opencode.agent_permissions. The S2 key (signout_url) is added by its slice;
	// code_url and code_hosts are S5's.
	{Path: "console.listen", Env: "CIRAK_CONSOLE_LISTEN", Guarded: true},
	{Path: "console.tls_cert", Env: "CIRAK_CONSOLE_TLS_CERT", Guarded: true, AbsPath: true},
	{Path: "console.tls_key", Env: "CIRAK_CONSOLE_TLS_KEY", Guarded: true, Secret: true, AbsPath: true},
	{Path: "console.socket", Env: "CIRAK_CONSOLE_SOCKET", Guarded: true, AbsPath: true},
	{Path: "console.projects_socket", Env: "CIRAK_CONSOLE_PROJECTS_SOCKET", Guarded: true, AbsPath: true},
	{Path: "console.extensions_socket", Env: "CIRAK_CONSOLE_EXTENSIONS_SOCKET", Guarded: true, AbsPath: true},
	{Path: "console.profiles_socket", Env: "CIRAK_CONSOLE_PROFILES_SOCKET", Guarded: true, AbsPath: true},
	{Path: "console.github_client_id", Env: "CIRAK_CONSOLE_GITHUB_CLIENT_ID", Guarded: true}, // ADR-038 A4 CN5: public (not a secret): the client id of the OAuth app of the GitHub device flow
	{Path: "console.workers_socket", Env: "CIRAK_CONSOLE_WORKERS_SOCKET", Guarded: true, AbsPath: true},
	{Path: "console.login_socket", Env: "CIRAK_CONSOLE_LOGIN_SOCKET", Guarded: true, AbsPath: true},           // LOGIN-L2b-2 (D161): the console login's write socket (test, on, off, link)
	{Path: "console.workspaces_socket", Env: "CIRAK_CONSOLE_WORKSPACES_SOCKET", Guarded: true, AbsPath: true}, // ADR-038 A6 TF1c: the workspace start and stop socket
	{Path: "console.settings_socket", Env: "CIRAK_CONSOLE_SETTINGS_SOCKET", Guarded: true, AbsPath: true},     // SETTINGS-S4 (D202): the settings write socket of the Bridge (change one key of the free class)
	{Path: "console.hosts", Env: "CIRAK_CONSOLE_HOSTS", Kind: List, List: Comma, Guarded: true},
	{Path: "console.gate_secret_file", Env: "CIRAK_CONSOLE_GATE_SECRET_FILE", Guarded: true, Secret: true, AbsPath: true},
	{Path: "console.allowed_identities", Env: "CIRAK_CONSOLE_ALLOWED_IDENTITIES", Guarded: true},
	{Path: "console.login", Env: "CIRAK_CONSOLE_LOGIN", Guarded: true, Default: "proxy"},                                                   // LOGIN-L1 (ADR-031 A4): proxy (today) or both (the proxy and one OIDC provider)
	{Path: "console.login_providers", Env: "CIRAK_CONSOLE_LOGIN_PROVIDERS", Guarded: true},                                                 // LOGIN-L1: a JSON array of one provider (issuer, client_id, client_secret_file, identities); the secret is a file, never a value
	{Path: "console.login_settings_file", Env: "CIRAK_CONSOLE_LOGIN_SETTINGS_FILE", Guarded: true, AbsPath: true},                          // LOGIN-L2b-3 (D161): the provider's settings written by the console (the secret is in `<it>.secret`); the other source than console.login_providers
	{Path: "console.login_allow_private_issuer", Env: "CIRAK_CONSOLE_LOGIN_ALLOW_PRIVATE_ISSUER", Kind: Bool, Guarded: true, Default: "0"}, // LOGIN-L2b-3 FIX-2269: the operator's own config may name a provider on a private address (never a provider typed in the console)
	{Path: "console.trusted_proxies", Env: "CIRAK_CONSOLE_TRUSTED_PROXIES", Kind: List, List: Comma, Guarded: true},                        // FIRST-LOGIN (D191): the reverse proxies whose forwarded address counts for the password sign-in
	{Path: "console.password_dir", Env: "CIRAK_CONSOLE_PASSWORD_DIR", Guarded: true, AbsPath: true},                                        // FIRST-LOGIN (D188): the 0700 directory of the console's password sign-in from a setup code; never beside a provider
	{Path: "console.login_state_file", Env: "CIRAK_CONSOLE_LOGIN_STATE_FILE", Guarded: true, AbsPath: true},                                // LOGIN-L2: the file that holds the provider's state (draft, tested, on) and the reset's mark
	{Path: "console.agent_workspaces", Env: "CIRAK_CONSOLE_AGENT_WORKSPACES", Guarded: true},                                               // D78: a JSON array of objects, kept as one string
	// ADR-031 S5: the "Open in VS Code" deep link (https only; the host must be one of code_hosts).
	{Path: "console.code_url", Env: "CIRAK_CONSOLE_CODE_URL", Guarded: true},
	{Path: "console.code_hosts", Env: "CIRAK_CONSOLE_CODE_HOSTS", Kind: List, List: Comma, Guarded: true},
	// ADR-032 S1 (D54 Q5): closed tokens the doctor prints as acknowledged instead of counting as a warning; never a refusal.
	// ADR-042 M1.1 (task #2240): the machines' loopback listener and the file of the machines it lets in. Both unset: nothing is opened and the Bridge is byte for byte what it was.
	{Path: "machines.listen", Env: "CIRAK_MACHINES_LISTEN", Guarded: true},
	{Path: "machines.registry_file", Env: "CIRAK_MACHINES_REGISTRY_FILE", Guarded: true, AbsPath: true},
	// ADR-042 M1.2b (task #2300): the pairing's three keys. All three or none (with the two above); none: no pairing route, no pair socket, byte for byte M1.1.
	{Path: "machines.server_key_file", Env: "CIRAK_MACHINES_SERVER_KEY_FILE", Guarded: true, Secret: true, AbsPath: true},
	{Path: "machines.host", Env: "CIRAK_MACHINES_HOST", Guarded: true},
	{Path: "machines.pair_socket", Env: "CIRAK_MACHINES_PAIR_SOCKET", Guarded: true, AbsPath: true},
	// ADR-042 A2 N0/N1/N2 (task #2496): the node form. server.role is main (today's Cirak, byte for byte) or node: the node refuses every key of the main form and opens one page on this computer only.
	{Path: "server.role", Env: "CIRAK_ROLE", Guarded: true, Default: "main"},
	{Path: "node.listen", Env: "CIRAK_NODE_LISTEN", Guarded: true, Default: "127.0.0.1:8080"},
	{Path: "node.state_dir", Env: "CIRAK_NODE_STATE_DIR", Guarded: true, AbsPath: true},
	{Path: "doctor.acknowledge", Env: "CIRAK_DOCTOR_ACKNOWLEDGE", Kind: List, List: Comma, Guarded: true},
	// ADR-033 S1 (D55): the project registry. remote_allow is a list of GitHub ORGANISATION names (never a URL); clone_root and registry_dir are absolute
	// directories; credential_file is a REFERENCE to the read-only token file (a secret reference, never read in S1); the two caps are integers.
	{Path: "projects.remote_allow", Env: "CIRAK_PROJECTS_REMOTE_ALLOW", Kind: List, List: Comma, Guarded: true},
	{Path: "projects.clone_root", Env: "CIRAK_PROJECTS_CLONE_ROOT", Guarded: true, AbsPath: true},
	{Path: "projects.registry_dir", Env: "CIRAK_PROJECTS_REGISTRY_DIR", Guarded: true, AbsPath: true},
	{Path: "projects.default_harnesses", Env: "CIRAK_PROJECTS_DEFAULT_HARNESSES", Kind: List, List: Comma, Guarded: true, Default: "opencode"},
	{Path: "projects.credential_file", Env: "CIRAK_PROJECTS_CREDENTIAL_FILE", Guarded: true, Secret: true, AbsPath: true},
	{Path: "projects.max_projects", Env: "CIRAK_PROJECTS_MAX_PROJECTS", Kind: Int, Guarded: true, Default: "50"},
	{Path: "projects.onboard_per_hour", Env: "CIRAK_PROJECTS_ONBOARD_PER_HOUR", Kind: Int, Guarded: true, Default: "10"},
	{Path: "projects.credential_helper", Env: "CIRAK_PROJECTS_CREDENTIAL_HELPER", Guarded: true, AbsPath: true},
	{Path: "projects.clone_max_bytes", Env: "CIRAK_PROJECTS_CLONE_MAX_BYTES", Kind: Int, Guarded: true, Default: "2147483648"},
	{Path: "projects.clone_timeout_s", Env: "CIRAK_PROJECTS_CLONE_TIMEOUT_S", Kind: Int, Guarded: true, Default: "600"},
	{Path: "projects.trust_project_config", Env: "CIRAK_PROJECTS_TRUST_PROJECT_CONFIG", Kind: List, List: Comma, Guarded: true},
	// PUB-1 (ADR-022 A3): publishing an agent's branch. Off by default; the token is the Bridge's own, separate from projects.credential_file and from the console's GitHub connection.
	{Path: "publish.enabled", Env: "CIRAK_PUBLISH_ENABLED", Kind: Bool, Guarded: true, Default: "0"},
	{Path: "publish.credential_file", Env: "CIRAK_PUBLISH_CREDENTIAL_FILE", Guarded: true, Secret: true, AbsPath: true},
	{Path: "publish.credential_helper", Env: "CIRAK_PUBLISH_CREDENTIAL_HELPER", Guarded: true, AbsPath: true},
	{Path: "publish.max_bundle_bytes", Env: "CIRAK_PUBLISH_MAX_BUNDLE_BYTES", Kind: Int, Guarded: true, Default: "67108864"},
	{Path: "publish.max_commits", Env: "CIRAK_PUBLISH_MAX_COMMITS", Kind: Int, Guarded: true, Default: "200"},
	{Path: "publish.max_per_hour", Env: "CIRAK_PUBLISH_MAX_PER_HOUR", Kind: Int, Guarded: true, Default: "10"},
	{Path: "publish.max_object_bytes", Env: "CIRAK_PUBLISH_MAX_OBJECT_BYTES", Kind: Int, Guarded: true, Default: "16777216"},
	{Path: "publish.accept_same_user", Env: "CIRAK_PUBLISH_ACCEPT_SAME_USER", Kind: Bool, Guarded: true, Default: "0"},
	{Path: "publish.max_open_pull_requests", Env: "CIRAK_PUBLISH_MAX_OPEN_PULL_REQUESTS", Kind: Int, Guarded: true, Default: "10"}, // PUB-2 (ADR-022 A3 section 5): 1 to 100 (one page of GitHub's list), checked at start
	{Path: "limits.token_max_lifetime", Env: "CIRAK_TOKEN_MAX_LIFETIME", Guarded: true, Default: "24h"},
	{Path: "limits.claude_max_turns", Env: "CIRAK_CLAUDE_MAX_TURNS", Kind: Int, Guarded: true, Default: "20"},
	{Path: "limits.claude_max_budget_usd", Env: "CIRAK_CLAUDE_MAX_BUDGET_USD", Guarded: true},
	{Path: "limits.claude_run_max", Env: "CIRAK_CLAUDE_RUN_MAX", Guarded: true, Default: "15m"},
	{Path: "limits.claude_worker_max_turns", Env: "CIRAK_CLAUDE_WORKER_MAX_TURNS", Kind: Int, Guarded: true, Default: "300"},
	{Path: "limits.claude_worker_run_max", Env: "CIRAK_CLAUDE_WORKER_RUN_MAX", Guarded: true, Default: "3h"},
	{Path: "limits.claude_worker_max_budget_usd", Env: "CIRAK_CLAUDE_WORKER_MAX_BUDGET_USD", Guarded: true},
	{Path: "limits.claude_worker_min_free", Env: "CIRAK_CLAUDE_WORKER_MIN_FREE", Kind: Int, Guarded: true, Default: "4294967296"},
	// ADR-017 A2 S3 (D32 Q13) amends ADR-027 section 1.3 with the operator liveness thresholds, in
	// seconds. The runtime validator (execution.ParseLivenessEnv) enforces the A2.6 bounds; the file key
	// and its CIRAK_* environment name resolve to the same value under the every-key rule.
	{Path: "liveness.no_progress_s", Env: "CIRAK_LIVENESS_NO_PROGRESS_S", Kind: Int, Guarded: true, Default: "120"},
	{Path: "liveness.tool_long_s", Env: "CIRAK_LIVENESS_TOOL_LONG_S", Kind: Int, Guarded: true, Default: "600"},
	// BUG-UNKNOWN-BUSY (#993): how long the background monitor keeps following a run that is still natively busy past 5 minutes.
	{Path: "liveness.monitor_max_s", Env: "CIRAK_LIVENESS_MONITOR_MAX_S", Kind: Int, Guarded: true, Default: "7200"},
}

// Names that are read by the daemon and are not schema keys: the config location, and the
// environment-only inline secrets (the file has no inline-secret key, section 1.3).
const (
	EnvConfig         = "CIRAK_CONFIG"
	EnvInlineToken    = "CIRAK_TOKEN"
	EnvInlinePassword = "OPENCODE_SERVER_PASSWORD"
	EnvCredentialsDir = "CREDENTIALS_DIRECTORY"
	// EnvDashboardLabel is the optional dashboard instance label (ADR-023 A1.8). It is read by the dashboard from
	// the environment and is not a schema key (ADR-027 section 1.3 does not list it), so it is a known name that
	// `config check` must not report as unknown.
	EnvDashboardLabel = "CIRAK_DASHBOARD_LABEL"
)

var byPath = func() map[string]*Key {
	m := make(map[string]*Key, len(Keys))
	for i := range Keys {
		m[Keys[i].Path] = &Keys[i]
	}
	return m
}()

// Lookup returns the key of a path ("" for an unknown one).
func Lookup(path string) (Key, bool) {
	k, ok := byPath[path]
	if !ok {
		return Key{}, false
	}
	return *k, true
}

// KnownEnvNames returns every CIRAK_* name the daemon understands, for the unknown-name warning of config
// check. Its legacy twin shares the suffix (ADR-026).
func KnownEnvNames() map[string]bool {
	m := map[string]bool{EnvConfig: true, EnvInlineToken: true, EnvDashboardLabel: true}
	for _, k := range Keys {
		m[k.Env] = true
	}
	return m
}

// listSeparator is the separator of a PathList.
var listSeparator = string(os.PathListSeparator)

func (k Key) separator() string {
	switch k.List {
	case Comma:
		return ","
	case PathList:
		return listSeparator
	}
	return ""
}

// node is the schema as a tree, for the strict walk of a file.
type node struct {
	children map[string]*node
	key      *Key
}

var tree = func() *node {
	root := &node{children: map[string]*node{}}
	for i := range Keys {
		n := root
		parts := strings.Split(Keys[i].Path, ".")
		for j, p := range parts {
			c := n.children[p]
			if c == nil {
				c = &node{children: map[string]*node{}}
				n.children[p] = c
			}
			if j == len(parts)-1 {
				c.key = &Keys[i]
			}
			n = c
		}
	}
	return root
}()
