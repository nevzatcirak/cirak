package config

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

const goodUUID = "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"

func TestParseAcceptsTheDocumentedShape(t *testing.T) {
	f, err := Parse([]byte(`{
	  "server": {"role": "main", "listen": "127.0.0.1:8080", "read_only": false, "public_origin": "", "principal": "", "tls": {"cert_file": "", "key_file": ""}},
	  "auth": {"mode": "bearer", "oauth_store": "/var/lib/cirak/oauth/grants.json"},
	  "token": {"file": "/etc/cirak/token", "credential": "", "expires": "2026-11-28T13:07:47Z"},
	  "harness": {"opencode": {"url": "http://127.0.0.1:4096", "username": "", "password_file": "/etc/cirak/opencode-password", "password_credential": "", "models": ["provider/a"], "agents": ["build"], "agent_permissions": "{}"},
	              "claude": {"command": "", "sessions_file": "", "versions": "", "history_dir": "", "home": "", "model": "", "lang": "C.UTF-8", "models": ["sonnet"],
	                         "mode": "two_user", "path": [], "deny_paths": [], "worker_roots": [], "worker_egress": [], "worker_account_extensions": false, "worker_mcp_deny": []}},
	  "acl": {"roots": ["/opt/harness-bridge-test/workspace"], "sessions": ["ses_example", "claudecode:` + goodUUID + `"]},
	  "writer": {"lock_dir": "/var/lib/cirak/writer-locks", "admin_socket": "/run/cirak-admin/admin.sock"},
	  "lifecycle": {"config_file": "/etc/cirak/lifecycle.json"}, "overlay": {"dir": "/var/lib/cirak/overlay"}, "settings": {"dir": "/var/lib/cirak/settings"},
	  "workspace": {"provider": "host", "templates_file": "", "state_dir": "", "artifact_dir": "", "docker": {"host": "", "mode": "rootless", "daemon_uid": "", "uid_map": "", "state_volume": "", "apps_volume": ""}, "kubernetes": {"parts_image": "", "parts_copy": false, "storage_class": "", "runtime_class": ""}, "apps_dir": "", "profile_secrets": false, "egress_proxy_image": "", "default_template": "", "opencode_in_workspaces": false, "code_server_exec_relay": false, "start_min_free_gib": 2, "host_disk_gib": 0, "host_memory_mib": 0, "registry_allow": [], "own_registries": ""},
	  "permission": {"relay": "off", "incarnation": "off"},
	  "dashboard": {"socket": "/run/cirak-dashboard/dash.sock", "addr": "", "redact_extra": []},
	  "console": {"settings_socket": "/run/cirak-dashboard/settings.sock", "locked_keys": ["server.listen"], "listen": "10.0.0.2:9443", "tls_cert": "/etc/cirak/console.crt", "tls_key": "/etc/cirak/console.key", "socket": "/run/cirak-dashboard/dash.sock", "projects_socket": "/run/cirak-projects/projects.sock", "extensions_socket": "/run/cirak-extensions/extensions.sock", "github_client_id": "Iv1.0123456789abcdef", "profiles_socket": "/run/cirak-profiles/profiles.sock", "workspaces_socket": "/run/cirak-workspaces/ws.sock", "workers_socket": "/run/cirak-console-workers/workers.sock", "hosts": ["console.example.test"], "gate_secret_file": "/etc/cirak/console-gate.secret", "code_url": "https://code.example.test/", "code_hosts": ["code.example.test"], "agent_workspaces": "[{\"path\":\"/srv/a\",\"label\":\"A\"}]", "allowed_identities": "[{\"user\":\"maintainer\",\"email\":\"maintainer@example.test\"}]", "login": "both", "login_state_file": "/var/lib/cirak/console-login.json", "password_dir": "/var/lib/cirak/console-password", "trusted_proxies": ["10.0.0.1"], "login_settings_file": "/var/lib/cirak/console-login-settings.json", "login_allow_private_issuer": false, "login_socket": "/run/cirak/login.sock", "login_providers": "[{\"issuer\":\"https://id.example.test/realms/cirak\",\"client_id\":\"cirak-console\",\"client_secret_file\":\"/etc/cirak/oidc.secret\",\"identities\":[{\"sub\":\"abc-123\"}]}]"},
	  "projects": {"remote_allow": ["shyntr"], "clone_root": "/srv/cirak/projects", "registry_dir": "/var/lib/cirak/projects", "default_harnesses": ["opencode"], "credential_file": "/etc/cirak/github-token", "max_projects": 50, "onboard_per_hour": 10, "credential_helper": "/opt/cirak/bin/git-credential-helper", "clone_max_bytes": 2147483648, "clone_timeout_s": 600, "trust_project_config": []},
	  "publish": {"enabled": false, "credential_file": "/etc/cirak/publish-token", "credential_helper": "/usr/local/libexec/cirak-publish-helper", "max_bundle_bytes": 67108864, "max_commits": 200, "max_per_hour": 10, "max_object_bytes": 16777216, "accept_same_user": false, "max_open_pull_requests": 10},
	  "limits": {"token_max_lifetime": "168h", "claude_max_turns": 20, "claude_max_budget_usd": "", "claude_run_max": "15m", "claude_worker_max_turns": 300, "claude_worker_run_max": "3h", "claude_worker_max_budget_usd": "", "claude_worker_min_free": 4294967296},
	  "liveness": {"no_progress_s": 120, "tool_long_s": 600, "monitor_max_s": 7200},
	  "doctor": {"acknowledge": ["shared_account"]},
	  "node": {"listen": "127.0.0.1:8080", "state_dir": ""},
	  "machines": {"listen": "127.0.0.1:9443", "registry_file": "/etc/cirak/machines.json", "server_key_file": "/etc/cirak/machines-server.key", "host": "nodes.nevzatcirak.com", "pair_socket": "/run/cirak-machines/pair.sock"}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Values) != len(Keys) {
		t.Fatalf("the documented example sets every key: %d of %d", len(f.Values), len(Keys))
	}
	for path, want := range map[string]string{
		"server.read_only": "0", "limits.claude_max_turns": "20", "acl.sessions": "ses_example,claudecode:" + goodUUID,
		"acl.roots": "/opt/harness-bridge-test/workspace", "dashboard.redact_extra": "", "token.expires": "2026-11-28T13:07:47Z",
		"doctor.acknowledge": "shared_account",
	} {
		if got := f.EnvForm(path); got != want {
			t.Errorf("EnvForm(%s) = %q, want %q", path, got, want)
		}
	}
	if !f.Has("server.public_origin") || f.EnvForm("server.public_origin") != "" {
		t.Error("an empty string is a present explicit unset")
	}
	if f.Has("nope") || (*File)(nil).Has("server.listen") {
		t.Error("Has on a missing key or a nil file")
	}
}

func TestParseRefusals(t *testing.T) {
	big := `{"server":{"listen":"` + strings.Repeat("a", MaxFileSize) + `"}}`
	cases := []struct{ name, in, want string }{
		{"unknown top key", `{"surprise":{}}`, `unknown config key "surprise"`},
		{"unknown nested key", `{"server":{"nope":1}}`, `unknown config key "server.nope"`},
		{"inline token key", `{"token":{"value":"x"}}`, `unknown config key "token.value"`},
		{"inline password key", `{"harness":{"opencode":{"password":"x"}}}`, `unknown config key "harness.opencode.password"`},
		{"duplicate top key", `{"server":{},"server":{}}`, `repeats the key "server"`},
		{"duplicate nested key", `{"server":{"listen":"a","listen":"b"}}`, `repeats the key "listen"`},
		{"wrong type string", `{"server":{"listen":1}}`, "must be a string"},
		{"wrong type bool", `{"server":{"read_only":"true"}}`, "must be true or false"},
		{"wrong type int", `{"limits":{"claude_max_turns":"20"}}`, "must be an integer"},
		{"float int", `{"limits":{"claude_max_turns":2.5}}`, "must be an integer"},
		{"wrong type list", `{"acl":{"roots":"/a"}}`, "must be an array of strings"},
		{"list element type", `{"acl":{"roots":[1]}}`, "must be an array of strings"},
		{"null", `{"server":{"listen":null}}`, "must be a string"},
		{"section not object", `{"server":"x"}`, `config key "server" must be an object`},
		{"key is an object", `{"server":{"listen":{}}}`, "must be a string"},
		{"trailing document", `{} {}`, "data after the JSON object"},
		{"trailing garbage", `{}x`, "data after the JSON object"},
		{"not an object", `[]`, "must be one JSON object"},
		{"empty", ``, "not valid JSON"},
		{"comment", "{ // c\n}", "not valid JSON"},
		{"truncated", `{"server":`, "not valid JSON"},
		{"over 1 MiB", big, "larger than 1 MiB"},
		{"relative path", `{"token":{"file":"token"}}`, "absolute clean path"},
		{"unclean path", `{"token":{"file":"/etc/../etc/token"}}`, "absolute clean path"},
		{"relative root", `{"acl":{"roots":["relative"]}}`, "absolute clean path"},
		{"control character", `{"server":{"principal":"a\nb"}}`, "control character"},
		{"empty list entry", `{"acl":{"sessions":[""]}}`, "empty entry"},
		{"separator in session", `{"acl":{"sessions":["ses_a,ses_b"]}}`, `containing ","`},
		{"separator in root", `{"acl":{"roots":["/a:/b"]}}`, `containing ":"`},
		{"opencode prefix", `{"acl":{"sessions":["opencode:ses_abc"]}}`, "bare native ID"},
		{"uppercase claude uuid", `{"acl":{"sessions":["claudecode:0A1B2C3D-4E5F-4A6B-8C7D-9E0F1A2B3C4D"]}}`, "lower-case uuid"},
		{"unknown id shape", `{"acl":{"sessions":["thread_1"]}}`, "ses_... or claudecode"},
		{"too deep", strings.Repeat(`{"a":`, 20) + `1` + strings.Repeat(`}`, 20), "nested too deeply"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Parse([]byte(c.in))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want an error containing %q", err, c.want)
			}
		})
	}
}

// A refusal names keys, never a value: the value of a rejected secret-bearing key stays out of the message.
func TestParseErrorsCarryNoValue(t *testing.T) {
	canary := "CANARY-VALUE-0123456789abcdef"
	for _, in := range []string{
		`{"token":{"value":"` + canary + `"}}`, `{"server":{"listen":["` + canary + `"]}}`, `{"limits":{"claude_max_turns":"` + canary + `"}}`,
		`{"acl":{"sessions":["` + canary + `"]}}`, `{"token":{"file":"` + canary + `"}}`, `{"server":{"principal":"` + canary + `\n"}}`,
	} {
		if _, err := Parse([]byte(in)); err == nil || strings.Contains(err.Error(), canary) {
			t.Errorf("%s: %v", in, err)
		}
	}
}

func TestEveryKeyIsInTheSchemaOnceWithADistinctEnvName(t *testing.T) {
	seenPath, seenEnv := map[string]bool{}, map[string]bool{}
	for _, k := range Keys {
		if seenPath[k.Path] || seenEnv[k.Env] {
			t.Fatalf("duplicate %s / %s", k.Path, k.Env)
		}
		seenPath[k.Path], seenEnv[k.Env] = true, true
		if got, ok := Lookup(k.Path); !ok || got.Env != k.Env {
			t.Errorf("Lookup(%s)", k.Path)
		}
	}
	if len(Keys) != 136 {
		t.Errorf("the four K8S-6 workspace.kubernetes keys, the SETTINGS-S1 settings.dir and console.locked_keys keys, the SETTINGS-S4 console.settings_socket key, the START-SPACE workspace.start_min_free_gib key, the FIRST-LOGIN console.password_dir and console.trusted_proxies keys, the DOCKER-1 DF-2 workspace.docker.mode key, the DOCKER-1b workspace.docker.state_volume and apps_volume keys, the D256 workspace.docker.uid_map key, the D189 workspace.docker.daemon_uid key, the two ADR-042 M1.1 machines keys (machines.listen, machines.registry_file) and the three ADR-042 M1.2b pairing keys (machines.server_key_file, machines.host, machines.pair_socket), ADR-027 section 1.3, the WIRE-1a workspace.apps_dir key, the ADR-017 A2 liveness keys, the four ADR-030 S1 lists, the three ADR-021 A1 keys, the eight ADR-031 S1 and D78 console keys, the two LOGIN-L1 console login keys and the LOGIN-L2 console.login_state_file key and the LOGIN-L2b-2 console.login_socket key, the two S5 deep-link keys, the seven ADR-033 S1 and three S2 projects keys, the ADR-032 S1 doctor.acknowledge key, the #993 liveness.monitor_max_s key and the six ADR-035 S2 worker keys and the eight PUB-1 publish keys (ADR-022 A3) and the ADR-033 S3 projects.trust_project_config key and the ADR-033 S5 console.projects_socket key and the five ADR-038 W1 workspace keys and the ADR-039 S0 auth key, the S2 auth.oauth_store key and the two D81 worker-extension keys and the two ADR-038 A1 RG1 registry keys and the D85 console.extensions_socket key and the ADR-038 A2 HP1 console.profiles_socket key and the D98 workspace.profile_secrets key and the ADR-038 A4 CN5 console.github_client_id key and the D106 workspace.egress_proxy_image key and the CS2 workspace.code_server_exec_relay key and the ADR-038 A6 TF1c console.workspaces_socket key and the ADR-022 A1 WP1 workspace.default_template key and the ADR-039 S2 auth.oauth_store key and the LIMITS-1 workspace.host_memory_mib key and the SPLIT-1 workspace.host_disk_gib key and the PUB-2 publish.max_open_pull_requests key and the three NODE-N1 keys (server.role, node.listen, node.state_dir) have 98 keys, the schema has %d", len(Keys))
	}
	// Exactly one key is display-only (section 1.2).
	var open []string
	for _, k := range Keys {
		if !k.Guarded {
			open = append(open, k.Path)
		}
	}
	if len(open) != 1 || open[0] != "harness.claude.lang" {
		t.Errorf("the only unguarded key must be harness.claude.lang, got %v", open)
	}
	if _, ok := Lookup("token.value"); ok {
		t.Error("an inline-secret key exists")
	}
}

func TestListFormsMatchTheRuntime(t *testing.T) {
	f, err := Parse([]byte(`{"dashboard":{"redact_extra":["a","b\"c"]},"acl":{"roots":["/a","/b"],"sessions":["ses_a","ses_b"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := f.EnvForm("acl.roots"); got != "/a"+string(os.PathListSeparator)+"/b" {
		t.Errorf("roots: %q", got)
	}
	if got := f.EnvForm("acl.sessions"); got != "ses_a,ses_b" {
		t.Errorf("sessions: %q", got)
	}
	if got := f.EnvForm("dashboard.redact_extra"); got != `["a","b\"c"]` {
		t.Errorf("redact_extra is a JSON array: %q", got)
	}
}

// R1238-FIX-1 P3-4 (mutant B3): the file parser validates console.agent_workspaces with the same strict parser as the start; "" stays an explicit unset.
func TestParseValidatesAgentWorkspaces(t *testing.T) {
	for name, v := range map[string]string{
		"not json":         `nope`,
		"relative path":    `[{"path":"srv/a","label":"A"}]`,
		"duplicate path":   `[{"path":"/srv/a","label":"A"},{"path":"/srv/a","label":"B"}]`,
		"unknown field":    `[{"path":"/srv/a","label":"A","x":1}]`,
		"case variant key": `[{"Path":"/srv/a","label":"A"}]`,
		"bad harness":      `[{"path":"/srv/a","label":"A","harness":"vim"}]`,
		"null":             `null`,
	} {
		doc, _ := json.Marshal(map[string]any{"console": map[string]any{"agent_workspaces": v}})
		_, err := Parse(doc)
		if err == nil {
			t.Errorf("%s: the file parser accepted %s", name, v)
			continue
		}
		if strings.Contains(err.Error(), "srv/a") {
			t.Errorf("%s: the refusal carries the value: %v", name, err)
		}
	}
	for _, v := range []string{``, `[{"path":"/srv/a","label":"A"}]`} {
		doc, _ := json.Marshal(map[string]any{"console": map[string]any{"agent_workspaces": v}})
		if _, err := Parse(doc); err != nil {
			t.Errorf("%q refused: %v", v, err)
		}
	}
}

// ADR-038 A1 CS2: workspace.code_server_exec_relay is a guarded boolean that is off by default.
func TestTheCodeServerExecRelayKeyIsAGuardedBooleanThatIsOffByDefault(t *testing.T) {
	k, ok := Lookup("workspace.code_server_exec_relay")
	if !ok || k.Env != "CIRAK_WORKSPACE_CODE_SERVER_EXEC_RELAY" || k.Kind != Bool || !k.Guarded || k.Default != "0" {
		t.Fatalf("%+v %v", k, ok)
	}
}

// SECRETS-KEY (task #1592, D98): workspace.profile_secrets is a guarded boolean that is off by default.
func TestTheProfileSecretsKeyIsAGuardedBooleanThatIsOffByDefault(t *testing.T) {
	k, ok := Lookup("workspace.profile_secrets")
	if !ok || k.Env != "CIRAK_WORKSPACE_PROFILE_SECRETS" || k.Kind != Bool || !k.Guarded || k.Default != "0" {
		t.Fatalf("%+v %v", k, ok)
	}
}
