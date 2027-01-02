package node

import (
	"sort"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/config"
)

func TestParseRole(t *testing.T) {
	for in, want := range map[string]Role{"": RoleMain, "main": RoleMain, "node": RoleNode} {
		if got, err := ParseRole(in); err != nil || got != want {
			t.Errorf("%q: %v %v", in, got, err)
		}
	}
	for _, in := range []string{"Node", "NODE", "main ", "server", "worker", "1"} {
		if _, err := ParseRole(in); err == nil || !strings.Contains(err.Error(), "server.role") {
			t.Errorf("%q: %v", in, err)
		}
	}
}

// the keys of the main form, listed by hand: a key added to the schema is in neither list until a person puts it in one, and the test fails until then (A2 section 7, N0)
var mainForm = []string{
	"server.listen", "server.read_only", "server.public_origin", "server.principal", "server.tls.cert_file", "server.tls.key_file",
	"auth.mode", "auth.oauth_store", "token.file", "token.credential", "token.expires",
	"harness.opencode.url", "harness.opencode.username", "harness.opencode.password_file", "harness.opencode.password_credential", "harness.opencode.models", "harness.opencode.agents",
	"harness.opencode.agent_permissions", "harness.claude.models", "harness.claude.command", "harness.claude.sessions_file", "harness.claude.versions", "harness.claude.history_dir",
	"harness.claude.home", "harness.claude.model", "harness.claude.lang", "harness.claude.mode", "harness.claude.path", "harness.claude.deny_paths", "harness.claude.worker_roots",
	"harness.claude.worker_egress", "harness.claude.worker_account_extensions", "harness.claude.worker_mcp_deny",
	"acl.roots", "acl.sessions", "writer.lock_dir", "writer.admin_socket", "lifecycle.config_file", "overlay.dir", "settings.dir", "console.locked_keys", "console.settings_socket",
	"workspace.templates_file", "workspace.artifact_dir", "workspace.apps_dir", "workspace.egress_proxy_image", "workspace.opencode_in_workspaces", "workspace.default_template", "workspace.code_server_exec_relay",
	"workspace.host_disk_gib", "workspace.docker.mode", "workspace.docker.state_volume", "workspace.docker.apps_volume", "workspace.docker.daemon_uid", "workspace.docker.uid_map", "workspace.host_memory_mib", "workspace.start_min_free_gib", "workspace.kubernetes.parts_image", "workspace.kubernetes.parts_copy", "workspace.kubernetes.storage_class", "workspace.kubernetes.runtime_class", "workspace.profile_secrets", "workspace.registry_allow", "workspace.own_registries",
	"permission.relay", "permission.incarnation", "dashboard.socket", "dashboard.addr", "dashboard.redact_extra",
	"console.listen", "console.password_dir", "console.trusted_proxies", "console.tls_cert", "console.tls_key", "console.socket", "console.projects_socket", "console.extensions_socket", "console.profiles_socket", "console.github_client_id",
	"console.workers_socket", "console.login_socket", "console.workspaces_socket", "console.hosts", "console.gate_secret_file", "console.allowed_identities", "console.login",
	"console.login_providers", "console.login_settings_file", "console.login_allow_private_issuer", "console.login_state_file", "console.agent_workspaces", "console.code_url", "console.code_hosts",
	"machines.listen", "machines.registry_file", "machines.server_key_file", "machines.host", "machines.pair_socket",
	"projects.remote_allow", "projects.clone_root", "projects.registry_dir", "projects.default_harnesses", "projects.credential_file", "projects.max_projects", "projects.onboard_per_hour",
	"projects.credential_helper", "projects.clone_max_bytes", "projects.clone_timeout_s", "projects.trust_project_config",
	"publish.enabled", "publish.credential_file", "publish.credential_helper", "publish.max_bundle_bytes", "publish.max_commits", "publish.max_per_hour", "publish.max_object_bytes",
	"publish.accept_same_user", "publish.max_open_pull_requests",
	"limits.token_max_lifetime", "limits.claude_max_turns", "limits.claude_max_budget_usd", "limits.claude_run_max", "limits.claude_worker_max_turns", "limits.claude_worker_run_max",
	"limits.claude_worker_max_budget_usd", "limits.claude_worker_min_free", "liveness.no_progress_s", "liveness.tool_long_s", "liveness.monitor_max_s",
}

func TestEveryKeyOfTheSchemaIsEitherTheNodesOrTheMainForms(t *testing.T) {
	main := map[string]bool{}
	for _, k := range mainForm {
		if main[k] {
			t.Errorf("%s listed twice", k)
		}
		main[k] = true
	}
	var unlisted, stale []string
	seen := map[string]bool{}
	for _, k := range config.Keys {
		seen[k.Path] = true
		if AllowedInNode(k.Path) == main[k.Path] {
			unlisted = append(unlisted, k.Path)
		}
	}
	for k := range main {
		if !seen[k] {
			stale = append(stale, k)
		}
	}
	for k := range allowedInNode {
		if !seen[k] {
			stale = append(stale, k)
		}
	}
	sort.Strings(unlisted)
	sort.Strings(stale)
	if len(unlisted) > 0 || len(stale) > 0 {
		t.Errorf("a key of the schema is in neither list (or both): %v; a listed key is not in the schema: %v", unlisted, stale)
	}
}

func TestEveryKeyOfTheMainFormIsRefusedInTheNodeRole(t *testing.T) {
	for _, k := range mainForm {
		got := RefusedKeys([]string{k}, func(p string) bool { return p == k })
		if len(got) != 1 || got[0] != k {
			t.Errorf("%s was not refused", k)
		}
	}
	for k := range allowedInNode {
		if got := RefusedKeys([]string{k}, func(string) bool { return true }); len(got) != 0 {
			t.Errorf("%s (the node's own) was refused", k)
		}
	}
	if got := RefusedKeys([]string{"auth.mode", "node.listen"}, func(string) bool { return false }); len(got) != 0 {
		t.Errorf("a key that is not set was refused: %v", got)
	}
}

func TestCheckListen(t *testing.T) {
	for _, a := range []string{"", "127.0.0.1:8080", "[::1]:9000", "127.0.0.2:1"} {
		if err := CheckListen(a, false); err != nil {
			t.Errorf("%q outside a container: %v", a, err)
		}
	}
	for _, a := range []string{"0.0.0.0:8080", "192.168.1.5:8080", "[::]:8080", "localhost:8080", "127.0.0.1", "127.0.0.1:", "127.0.0.1:abc", ":8080", "8080"} {
		if err := CheckListen(a, false); err == nil {
			t.Errorf("%q accepted outside a container", a)
		}
	}
	// in a container the process listens on the container's own address; a name is still no address
	if err := CheckListen("172.17.0.2:8080", true); err != nil {
		t.Errorf("a container's own address: %v", err)
	}
	if err := CheckListen("0.0.0.0:8080", true); err != nil {
		t.Errorf("0.0.0.0 in a container: %v", err)
	}
	if err := CheckListen("example.com:8080", true); err == nil {
		t.Error("a host name in a container")
	}
}
