package console

import (
	"strings"
	"testing"
)

func goodEnv() map[string]string {
	return map[string]string{
		"CIRAK_CONSOLE_LISTEN":             "10.20.30.40:9443",
		"CIRAK_CONSOLE_TLS_CERT":           "/etc/cirak/console.crt",
		"CIRAK_CONSOLE_TLS_KEY":            "/etc/cirak/console.key",
		"CIRAK_CONSOLE_SOCKET":             "/run/user/1000/cirak/dashboard.sock",
		"CIRAK_CONSOLE_HOSTS":              "console.example.test",
		"CIRAK_CONSOLE_GATE_SECRET_FILE":   "/etc/cirak/console-gate.secret",
		"CIRAK_CONSOLE_ALLOWED_IDENTITIES": `[{"user":"maintainer-decoy","email":"maintainer@example.test"}]`,
	}
}

func load(env map[string]string) (Config, error) {
	c, err := ConfigFromEnv(func(k string) string { return env[k] })
	if err != nil {
		return c, err
	}
	return c, c.Validate()
}

func TestGoodConfigLoads(t *testing.T) {
	c, err := load(goodEnv())
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != "10.20.30.40:9443" || len(c.Hosts) != 1 || c.Hosts[0] != "console.example.test" || len(c.Identities) != 1 ||
		c.Identities[0].User != "maintainer-decoy" || c.Identities[0].Email != "maintainer@example.test" || c.Socket == "" || c.GateSecretFile == "" {
		t.Fatalf("config = %+v", c)
	}
}

func TestStartIsRefusedWithoutAnyRequiredPiece(t *testing.T) {
	for _, key := range []string{"CIRAK_CONSOLE_LISTEN", "CIRAK_CONSOLE_TLS_CERT", "CIRAK_CONSOLE_TLS_KEY", "CIRAK_CONSOLE_SOCKET",
		"CIRAK_CONSOLE_HOSTS", "CIRAK_CONSOLE_GATE_SECRET_FILE", "CIRAK_CONSOLE_ALLOWED_IDENTITIES"} {
		env := goodEnv()
		delete(env, key)
		if _, err := load(env); err == nil {
			t.Errorf("start accepted a configuration without %s", key)
		}
	}
}

func TestStartRefusalsOfTheValues(t *testing.T) {
	cases := map[string]map[string]string{
		"public listen":        {"CIRAK_CONSOLE_LISTEN": "8.8.8.8:9443"},
		"wildcard listen":      {"CIRAK_CONSOLE_LISTEN": "0.0.0.0:9443"},
		"ipv6 wildcard":        {"CIRAK_CONSOLE_LISTEN": "[::]:9443"},
		"name listen":          {"CIRAK_CONSOLE_LISTEN": "console.example.test:9443"},
		"no port":              {"CIRAK_CONSOLE_LISTEN": "10.20.30.40"},
		"port zero":            {"CIRAK_CONSOLE_LISTEN": "10.20.30.40:0"},
		"relative cert":        {"CIRAK_CONSOLE_TLS_CERT": "console.crt"},
		"relative key":         {"CIRAK_CONSOLE_TLS_KEY": "console.key"},
		"relative socket":      {"CIRAK_CONSOLE_SOCKET": "dashboard.sock"},
		"relative secret file": {"CIRAK_CONSOLE_GATE_SECRET_FILE": "gate.secret"},
		"unclean secret path":  {"CIRAK_CONSOLE_GATE_SECRET_FILE": "/etc/cirak/../cirak/gate.secret"},
		"star host":            {"CIRAK_CONSOLE_HOSTS": "*"},
		"host with port":       {"CIRAK_CONSOLE_HOSTS": "console.example.test:443"},
		"host trailing dot":    {"CIRAK_CONSOLE_HOSTS": "console.example.test."},
		"host with slash":      {"CIRAK_CONSOLE_HOSTS": "console.example.test/x"},
		"empty host entry":     {"CIRAK_CONSOLE_HOSTS": "console.example.test,"},
		"empty allowlist":      {"CIRAK_CONSOLE_ALLOWED_IDENTITIES": `[]`},
		"two entries":          {"CIRAK_CONSOLE_ALLOWED_IDENTITIES": `[{"user":"a","email":"a@example.test"},{"user":"b","email":"b@example.test"}]`},
		"not json":             {"CIRAK_CONSOLE_ALLOWED_IDENTITIES": `maintainer`},
		"object not array":     {"CIRAK_CONSOLE_ALLOWED_IDENTITIES": `{"user":"a","email":"a@example.test"}`},
		"unknown field":        {"CIRAK_CONSOLE_ALLOWED_IDENTITIES": `[{"user":"a","email":"a@example.test","admin":true}]`},
		"trailing data":        {"CIRAK_CONSOLE_ALLOWED_IDENTITIES": `[{"user":"a","email":"a@example.test"}] x`},
		"empty user":           {"CIRAK_CONSOLE_ALLOWED_IDENTITIES": `[{"user":"","email":"a@example.test"}]`},
		"empty email":          {"CIRAK_CONSOLE_ALLOWED_IDENTITIES": `[{"user":"a","email":""}]`},
		"user with space":      {"CIRAK_CONSOLE_ALLOWED_IDENTITIES": `[{"user":"a b","email":"a@example.test"}]`},
		"user with control":    {"CIRAK_CONSOLE_ALLOWED_IDENTITIES": `[{"user":"a\u0001","email":"a@example.test"}]`},
		"user too long":        {"CIRAK_CONSOLE_ALLOWED_IDENTITIES": `[{"user":"` + strings.Repeat("a", 40) + `","email":"a@example.test"}]`},
		"email without at":     {"CIRAK_CONSOLE_ALLOWED_IDENTITIES": `[{"user":"a","email":"example.test"}]`},
		"email two ats":        {"CIRAK_CONSOLE_ALLOWED_IDENTITIES": `[{"user":"a","email":"a@b@example.test"}]`},
		"email with newline":   {"CIRAK_CONSOLE_ALLOWED_IDENTITIES": `[{"user":"a","email":"a@example.test\n"}]`},
		"email non-ascii":      {"CIRAK_CONSOLE_ALLOWED_IDENTITIES": `[{"user":"a","email":"ä@example.test"}]`},
	}
	for name, over := range cases {
		env := goodEnv()
		for k, v := range over {
			env[k] = v
		}
		if _, err := load(env); err == nil {
			t.Errorf("%s: the configuration was accepted", name)
		}
	}
}

func TestUpperCaseHostEntriesAreStoredLowerCase(t *testing.T) {
	env := goodEnv()
	env["CIRAK_CONSOLE_HOSTS"] = "Console.Example.TEST"
	c, err := load(env)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Hosts) != 1 || c.Hosts[0] != "console.example.test" {
		t.Fatalf("hosts = %v", c.Hosts)
	}
}

func TestLoopbackListenIsAllowedLikeTheBridge(t *testing.T) {
	env := goodEnv()
	env["CIRAK_CONSOLE_LISTEN"] = "127.0.0.1:9443"
	if _, err := load(env); err != nil {
		t.Fatal(err)
	}
}

// ADR-033 S5: console.projects_socket is optional (unset: the gate is read-only), absolute and clean, and never the dashboard socket.
func TestProjectsSocketKeyIsOptionalAbsoluteAndNeverTheDashboardSocket(t *testing.T) {
	c, err := load(goodEnv())
	if err != nil || c.ProjectsSocket != "" {
		t.Fatalf("unset: %+v %v", c, err)
	}
	e := goodEnv()
	e["CIRAK_CONSOLE_PROJECTS_SOCKET"] = "/run/user/1000/cirak/projects.sock"
	if c, err := load(e); err != nil || c.ProjectsSocket != "/run/user/1000/cirak/projects.sock" {
		t.Fatalf("set: %+v %v", c, err)
	}
	for name, v := range map[string]string{"relative": "projects.sock", "unclean": "/run/x/../projects.sock", "the dashboard socket": "/run/user/1000/cirak/dashboard.sock", "trailing slash": "/run/x/"} {
		e := goodEnv()
		e["CIRAK_CONSOLE_PROJECTS_SOCKET"] = v
		if _, err := load(e); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// D85 item 4: console.extensions_socket is optional, absolute and clean, and is neither the dashboard socket nor the projects socket.
func TestExtensionsSocketKeyIsOptionalAbsoluteAndItsOwnSocket(t *testing.T) {
	c, err := load(goodEnv())
	if err != nil || c.ExtensionsSocket != "" {
		t.Fatalf("unset: %+v %v", c, err)
	}
	e := goodEnv()
	e["CIRAK_CONSOLE_EXTENSIONS_SOCKET"] = "/run/user/1000/cirak/extensions.sock"
	if c, err := load(e); err != nil || c.ExtensionsSocket != "/run/user/1000/cirak/extensions.sock" {
		t.Fatalf("set: %+v %v", c, err)
	}
	e["CIRAK_CONSOLE_PROJECTS_SOCKET"] = "/run/user/1000/cirak/projects.sock"
	if _, err := load(e); err != nil {
		t.Fatalf("both sockets: %v", err)
	}
	for name, v := range map[string]string{"relative": "extensions.sock", "unclean": "/run/x/../extensions.sock", "the dashboard socket": "/run/user/1000/cirak/dashboard.sock", "trailing slash": "/run/x/"} {
		e := goodEnv()
		e["CIRAK_CONSOLE_EXTENSIONS_SOCKET"] = v
		if _, err := load(e); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	e = goodEnv()
	e["CIRAK_CONSOLE_PROJECTS_SOCKET"] = "/run/user/1000/cirak/projects.sock"
	e["CIRAK_CONSOLE_EXTENSIONS_SOCKET"] = "/run/user/1000/cirak/projects.sock"
	if _, err := load(e); err == nil {
		t.Error("the projects socket was accepted as the extensions socket")
	}
}

// ADR-038 A2 HP1: console.profiles_socket is optional, absolute and clean, and is none of the other three sockets.
func TestProfilesSocketKeyIsOptionalAbsoluteAndItsOwnSocket(t *testing.T) {
	c, err := load(goodEnv())
	if err != nil || c.ProfilesSocket != "" {
		t.Fatalf("unset: %+v %v", c, err)
	}
	e := goodEnv()
	e["CIRAK_CONSOLE_PROFILES_SOCKET"] = "/run/user/1000/cirak/profiles.sock"
	e["CIRAK_CONSOLE_PROJECTS_SOCKET"] = "/run/user/1000/cirak/projects.sock"
	e["CIRAK_CONSOLE_EXTENSIONS_SOCKET"] = "/run/user/1000/cirak/extensions.sock"
	if c, err := load(e); err != nil || c.ProfilesSocket != "/run/user/1000/cirak/profiles.sock" {
		t.Fatalf("all four sockets: %+v %v", c, err)
	}
	for name, v := range map[string]string{"relative": "profiles.sock", "unclean": "/run/x/../profiles.sock", "trailing slash": "/run/x/",
		"the dashboard socket": "/run/user/1000/cirak/dashboard.sock", "the projects socket": "/run/user/1000/cirak/projects.sock", "the extensions socket": "/run/user/1000/cirak/extensions.sock"} {
		e2 := goodEnv()
		e2["CIRAK_CONSOLE_PROJECTS_SOCKET"] = "/run/user/1000/cirak/projects.sock"
		e2["CIRAK_CONSOLE_EXTENSIONS_SOCKET"] = "/run/user/1000/cirak/extensions.sock"
		e2["CIRAK_CONSOLE_PROFILES_SOCKET"] = v
		if _, err := load(e2); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// Merge of ADR-038 A2 HP1 (profiles) and D91 (workers): the two sockets are two surfaces and never the same path, whichever is checked first.
func TestTheProfilesAndWorkersSocketsAreNeverTheSamePath(t *testing.T) {
	e := goodEnv()
	e["CIRAK_CONSOLE_PROFILES_SOCKET"] = "/run/user/1000/cirak/profiles.sock"
	e["CIRAK_CONSOLE_WORKERS_SOCKET"] = "/run/user/1000/cirak/workers.sock"
	if c, err := load(e); err != nil || c.ProfilesSocket == "" || c.WorkersSocket == "" {
		t.Fatalf("two different sockets: %+v %v", c, err)
	}
	same := goodEnv()
	same["CIRAK_CONSOLE_PROFILES_SOCKET"] = "/run/user/1000/cirak/shared.sock"
	same["CIRAK_CONSOLE_WORKERS_SOCKET"] = "/run/user/1000/cirak/shared.sock"
	if _, err := load(same); err == nil {
		t.Error("one path was accepted for the profiles and the workers socket")
	}
	// the clash is reported by the workers key (the check that carries the rule), so a removed check cannot hide behind the other one
	if _, err := load(same); err == nil || !strings.Contains(err.Error(), "console.workers_socket") {
		t.Errorf("the refusal does not come from the workers socket check: %v", err)
	}
}

// LOGIN-L2b-2 (D161): console.login_socket is optional, absolute and clean, none of the other sockets, and needs the state file it writes.
func TestLoginSocketKeyIsOptionalAbsoluteItsOwnSocketAndNeedsTheStateFile(t *testing.T) {
	c, err := load(goodEnv())
	if err != nil || c.LoginSocket != "" {
		t.Fatalf("unset: %+v %v", c, err)
	}
	ok := goodEnv()
	ok["CIRAK_CONSOLE_LOGIN_SOCKET"] = "/run/user/1000/cirak/login.sock"
	ok["CIRAK_CONSOLE_LOGIN_STATE_FILE"] = "/var/lib/cirak/console-login.json"
	if c, err := load(ok); err != nil || c.LoginSocket != "/run/user/1000/cirak/login.sock" {
		t.Fatalf("%+v %v", c, err)
	}
	for name, v := range map[string]string{"relative": "login.sock", "unclean": "/run/x/../login.sock", "trailing slash": "/run/x/", "the dashboard socket": "/run/user/1000/cirak/dashboard.sock",
		"the profiles socket": "/run/user/1000/cirak/profiles.sock", "the workspaces socket": "/run/user/1000/cirak/workspaces.sock"} {
		e := goodEnv()
		e["CIRAK_CONSOLE_PROFILES_SOCKET"] = "/run/user/1000/cirak/profiles.sock"
		e["CIRAK_CONSOLE_WORKSPACES_SOCKET"] = "/run/user/1000/cirak/workspaces.sock"
		e["CIRAK_CONSOLE_LOGIN_STATE_FILE"] = "/var/lib/cirak/console-login.json"
		e["CIRAK_CONSOLE_LOGIN_SOCKET"] = v
		if _, err := load(e); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	no := goodEnv()
	no["CIRAK_CONSOLE_LOGIN_SOCKET"] = "/run/user/1000/cirak/login.sock"
	if _, err := load(no); err == nil {
		t.Error("a login socket with no state file")
	}
}
