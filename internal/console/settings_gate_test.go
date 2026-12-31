package console

import (
	"strings"
	"testing"
)

// SETTINGS-S5 (task #2941, D200, D202): POST /settings/change is proxied to the Bridge's settings socket (console.settings_socket) only, with the body rebuilt from the two validated fields,
// audited with the key and never a value, and answered with closed fields only.

type setRig struct {
	g                               *Gate
	proj, ext, prof, work, wsp, set *fakeProjects
	dsh                             *fakeUpstream
	audit                           []ProjectAudit
}

func newSetGate(t *testing.T, on bool, status int, body string) *setRig {
	t.Helper()
	rig := &setRig{proj: &fakeProjects{}, ext: &fakeProjects{}, prof: &fakeProjects{}, work: &fakeProjects{}, wsp: &fakeProjects{}, set: &fakeProjects{status: status, body: body}}
	g, up, _ := newGate(t, func(o *Options) {
		o.ProjectsTransport, o.ExtensionsTransport, o.ProfilesTransport, o.WorkersTransport, o.WorkspacesTransport = rig.proj, rig.ext, rig.prof, rig.work, rig.wsp
		if on {
			o.SettingsTransport = rig.set
		}
		o.ProjectAudit = func(a ProjectAudit) { rig.audit = append(rig.audit, a) }
	})
	rig.g, rig.dsh = g, up
	return rig
}

func (r *setRig) others() int {
	return r.proj.count() + r.ext.count() + r.prof.count() + r.work.count() + r.wsp.count() + r.dsh.count()
}

func TestTheSettingsChangeReachesOnlyTheSettingsSocketWithTheTwoFieldsAndIsAuditedWithoutAValue(t *testing.T) {
	for in, want := range map[string]string{
		` { "value" : 300 , "key" : "liveness.no_progress_s" } `:            `{"key":"liveness.no_progress_s","value":300}`,
		`{"key":"server.read_only","value":true}`:                           `{"key":"server.read_only","value":true}`,
		`{"key":"harness.claude.model","value":"claude-x"}`:                 `{"key":"harness.claude.model","value":"claude-x"}`,
		`{"key":"harness.claude.model","value":""}`:                         `{"key":"harness.claude.model","value":""}`,
		`{"key":"doctor.acknowledge","value":["a","b"]}`:                    `{"key":"doctor.acknowledge","value":["a","b"]}`,
		`{"key":"doctor.acknowledge","value":[]}`:                           `{"key":"doctor.acknowledge","value":[]}`,
		`{"key":"limits.claude_worker_min_free","value":4294967296}`:        `{"key":"limits.claude_worker_min_free","value":4294967296}`,
		`{"key":"harness.claude.model","value":"<b>\u00e7</b>"}`:            `{"key":"harness.claude.model","value":"\u003cb\u003eç\u003c/b\u003e"}`,
		`{"key":"liveness.no_progress_s","value":-5}`:                       `{"key":"liveness.no_progress_s","value":-5}`,
		`{"key":"dashboard.redact_extra","value":["one line","two words"]}`: `{"key":"dashboard.redact_extra","value":["one line","two words"]}`,
	} {
		rig := newSetGate(t, true, 200, `{"restart_needed":true,"old":"secret","path":"/etc"}`)
		w := serve(rig.g, wreq("/settings/change", in))
		if w.Code != 200 || w.Body.String() != `{"restart_needed":true}` {
			t.Errorf("%s: %d %s", in, w.Code, w.Body.String())
			continue
		}
		if rig.others() != 0 || rig.set.count() != 1 || rig.set.calls[0].URL.Path != "/settings/change" || rig.set.bodies[0] != want {
			t.Errorf("%s: other %d settings %d body %v", in, rig.others(), rig.set.count(), rig.set.bodies)
			continue
		}
		if h := rig.set.calls[0].Header; len(h) != 2 || h.Get("Content-Type") != "application/json" || h.Get(HeaderOperator) != testUser {
			t.Errorf("%s: headers %v", in, h)
		}
		a := rig.audit
		if len(a) != 1 || a[0].Event != "settings_change" || a[0].Route != "/settings/change" || a[0].Action != "change" || a[0].Outcome != "accepted" || a[0].Operator != testUser || a[0].Project != "" ||
			!strings.HasPrefix(want, `{"key":"`+a[0].Setting+`"`) || a[0].Setting == "" {
			t.Errorf("%s: audit %+v", in, a)
		}
	}
}

func TestASettingsChangeOfAnotherShapeNeverReachesTheSocket(t *testing.T) {
	long := `"` + strings.Repeat("x", settingsValueMax+1) + `"`
	many := `[` + strings.Repeat(`"a",`, settingsItemsMax) + `"a"]`
	for name, body := range map[string]string{
		"no key":              `{"value":1}`,
		"no value":            `{"key":"liveness.tool_long_s"}`,
		"another field":       `{"key":"liveness.tool_long_s","value":1,"x":1}`,
		"a key twice":         `{"key":"liveness.tool_long_s","key":"server.listen","value":1}`,
		"a value twice":       `{"key":"liveness.tool_long_s","value":1,"value":2}`,
		"a capital name":      `{"Key":"liveness.tool_long_s","value":1}`,
		"a capital key":       `{"key":"Liveness.tool_long_s","value":1}`,
		"a key with a slash":  `{"key":"liveness/tool","value":1}`,
		"a key of five parts": `{"key":"a.b.c.d.e","value":1}`,
		"a key not a string":  `{"key":1,"value":1}`,
		"null":                `{"key":"liveness.tool_long_s","value":null}`,
		"a fraction":          `{"key":"liveness.tool_long_s","value":1.5}`,
		"an exponent":         `{"key":"liveness.tool_long_s","value":1e3}`,
		"too big a number":    `{"key":"liveness.tool_long_s","value":99999999999999999999}`,
		"an object":           `{"key":"liveness.tool_long_s","value":{"a":1}}`,
		"a list of numbers":   `{"key":"doctor.acknowledge","value":[1]}`,
		"a list of lists":     `{"key":"doctor.acknowledge","value":[["a"]]}`,
		"a list with null":    `{"key":"doctor.acknowledge","value":[null]}`,
		"a long text":         `{"key":"harness.claude.model","value":` + long + `}`,
		"too many items":      `{"key":"doctor.acknowledge","value":` + many + `}`,
		"a control character": `{"key":"harness.claude.model","value":"a\u0000b"}`,
		"a line break":        `{"key":"harness.claude.model","value":"a\nb"}`,
		"something after":     `{"key":"liveness.tool_long_s","value":1} {}`,
		"not an object":       `["liveness.tool_long_s",1]`,
		"empty":               ``,
	} {
		rig := newSetGate(t, true, 200, `{}`)
		if w := serve(rig.g, wreq("/settings/change", body)); w.Code == 200 || rig.set.count() != 0 || rig.others() != 0 {
			t.Errorf("%s: %d, settings calls %d", name, w.Code, rig.set.count())
		}
	}
	for name, target := range map[string]string{"a query": "/settings/change?x=1", "a sub-path": "/settings/change/x", "the list": "/settings/keys", "the page": "/settings", "a trailing slash": "/settings/change/"} {
		rig := newSetGate(t, true, 200, `{}`)
		if w := serve(rig.g, wreq(target, `{"key":"liveness.tool_long_s","value":1}`)); w.Code == 200 || rig.set.count() != 0 || rig.others() != 0 {
			t.Errorf("%s: %d, settings calls %d", name, w.Code, rig.set.count())
		}
	}
	rig := newSetGate(t, false, 200, `{}`)
	if w := serve(rig.g, wreq("/settings/change", `{"key":"liveness.tool_long_s","value":1}`)); w.Code != 404 || rig.others() != 0 {
		t.Errorf("without the settings socket: %d", w.Code)
	}
}

func TestARefusedSettingsChangeAnswersOnlyTheClosedCodeAndReason(t *testing.T) {
	rig := newSetGate(t, true, 403, `{"error_code":"REFUSED","reason":"second_yes_needed","old":"/srv","key":"x"}`)
	w := serve(rig.g, wreq("/settings/change", `{"key":"server.read_only","value":false}`))
	if w.Code != 403 || w.Body.String() != `{"error_code":"REFUSED","reason":"second_yes_needed"}` {
		t.Errorf("%d %s", w.Code, w.Body.String())
	}
	if len(rig.audit) != 1 || rig.audit[0].Outcome != "refused" || rig.audit[0].Code != "REFUSED" || rig.audit[0].Reason != "second_yes_needed" || rig.audit[0].Setting != "server.read_only" {
		t.Errorf("audit %+v", rig.audit)
	}
	rig = newSetGate(t, true, 409, `{"error_code":"<b>","reason":"Not Closed","restart_needed":true}`)
	if w := serve(rig.g, wreq("/settings/change", `{"key":"server.read_only","value":true}`)); w.Code != 409 || w.Body.String() != `{}` {
		t.Errorf("an open word passed: %d %s", w.Code, w.Body.String())
	}
	rig = newSetGate(t, true, 200, `nonsense`)
	if w := serve(rig.g, wreq("/settings/change", `{"key":"server.read_only","value":true}`)); w.Code != 200 || w.Body.String() != `{"restart_needed":true}` {
		t.Errorf("a success is always said as the restart it needs: %d %s", w.Code, w.Body.String())
	}
}

func TestTheSettingsSocketIsItsOwnInTheConsoleConfig(t *testing.T) {
	env := map[string]string{EnvSettingsSocket: "/run/cirak/settings.sock"}
	c, err := ConfigFromEnv(func(k string) string { return env[k] })
	if err != nil || c.SettingsSocket != "/run/cirak/settings.sock" {
		t.Fatalf("%v %q", err, c.SettingsSocket)
	}
	base := Config{Listen: "127.0.0.1:8443", TLSCert: "/c/crt", TLSKey: "/c/key", Socket: "/s/dash.sock", GateSecretFile: "/c/gate", Hosts: []string{"a.example.test"},
		Identities: []Identity{{User: "u", Email: "u@example.test"}}}
	for name, set := range map[string]func(c *Config){
		"relative":        func(c *Config) { c.SettingsSocket = "run/settings.sock" },
		"not clean":       func(c *Config) { c.SettingsSocket = "/run/../run/settings.sock" },
		"the dashboard's": func(c *Config) { c.SettingsSocket = c.Socket },
		"the projects'":   func(c *Config) { c.ProjectsSocket = "/run/p.sock"; c.SettingsSocket = "/run/p.sock" },
		"the extensions'": func(c *Config) { c.ExtensionsSocket = "/run/e.sock"; c.SettingsSocket = "/run/e.sock" },
		"the workers'":    func(c *Config) { c.WorkersSocket = "/run/w.sock"; c.SettingsSocket = "/run/w.sock" },
		"the profiles'":   func(c *Config) { c.ProfilesSocket = "/run/f.sock"; c.SettingsSocket = "/run/f.sock" },
		"the workspaces'": func(c *Config) { c.WorkspacesSocket = "/run/s.sock"; c.SettingsSocket = "/run/s.sock" },
		"the login socket's": func(c *Config) {
			c.LoginSocket = "/run/l.sock"
			c.LoginStateFile = "/run/l.json"
			c.SettingsSocket = "/run/l.sock"
		},
	} {
		c := base
		set(&c)
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "settings_socket") {
			t.Errorf("%s: %v", name, err)
		}
	}
	c = base
	c.SettingsSocket = "/run/cirak/settings.sock"
	if err := c.Validate(); err != nil {
		t.Errorf("its own socket: %v", err)
	}
}
