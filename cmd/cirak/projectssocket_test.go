package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/console"
	"github.com/nevzatcirak/cirak/internal/projects"
)

// ADR-033 S5 (D55 Q1): the Bridge serves the dedicated projects socket (console.projects_socket): a 0700 directory, a 0600 socket, and only the two POST
// templates of the projects handler. It is never the dashboard or the admin socket, and a read-only process opens none.

func writableWiring(t *testing.T) *projectsWiring {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "reg")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := &projects.Config{RemoteAllow: []string{"shyntr"}, CloneRoot: "/srv/p", RegistryDir: dir, DefaultHarnesses: []string{projects.HarnessOpenCode}, MaxProjects: 3, OnboardPerHour: 10}
	reg, err := projects.Open(cfg, map[string]bool{projects.HarnessOpenCode: true}, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(reg.Close)
	return &projectsWiring{cfg: cfg, reg: reg}
}

func sockDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("/tmp", "ps")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	if err := os.Chmod(d, 0o700); err != nil {
		t.Fatal(err)
	}
	return d
}

func psEnv(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestProjectsSocketRefusalsAndSilence(t *testing.T) {
	pw := writableWiring(t)
	d := sockDir(t)
	p := filepath.Join(d, "p.sock")
	if s, err := openProjectsSocket(psEnv(nil), pw, false); s != nil || err != nil {
		t.Fatalf("unset: %v %v", s, err)
	}
	if _, err := openProjectsSocket(psEnv(map[string]string{"CIRAK_CONSOLE_PROJECTS_SOCKET": p}), nil, false); err == nil || !strings.Contains(err.Error(), "projects") {
		t.Fatalf("the projects keys are not set: %v", err)
	}
	if s, err := openProjectsSocket(psEnv(map[string]string{"CIRAK_CONSOLE_PROJECTS_SOCKET": p}), pw, true); s != nil || err != nil {
		t.Fatalf("a read-only process opens no projects socket: %v %v", s, err)
	}
	if _, err := os.Lstat(p); err == nil {
		t.Fatal("a read-only process created the socket")
	}
	for _, other := range []string{"CIRAK_ADMIN_SOCKET", "CIRAK_DASHBOARD_SOCKET"} {
		if _, err := openProjectsSocket(psEnv(map[string]string{"CIRAK_CONSOLE_PROJECTS_SOCKET": p, other: p}), pw, false); err == nil || !strings.Contains(err.Error(), "must not be") {
			t.Errorf("the same path as %s: %v", other, err)
		}
	}
	if _, err := openProjectsSocket(psEnv(map[string]string{"CIRAK_CONSOLE_PROJECTS_SOCKET": "rel.sock"}), pw, false); err == nil {
		t.Error("a relative path was accepted")
	}
	loose := filepath.Join(sockDir(t), "x")
	if err := os.Mkdir(loose, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := openProjectsSocket(psEnv(map[string]string{"CIRAK_CONSOLE_PROJECTS_SOCKET": filepath.Join(loose, "p.sock")}), pw, false); err == nil {
		t.Error("a 0755 directory was accepted")
	}
}

func TestProjectsSocketServesOnlyTheTwoTemplates(t *testing.T) {
	pw := writableWiring(t)
	p := filepath.Join(sockDir(t), "p.sock")
	s, err := openProjectsSocket(psEnv(map[string]string{"CIRAK_CONSOLE_PROJECTS_SOCKET": p}), pw, false)
	if err != nil || s == nil {
		t.Fatalf("open: %v %v", s, err)
	}
	fi, err := os.Lstat(p)
	if err != nil || fi.Mode()&os.ModeSocket == 0 || fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket: %v %v", fi, err)
	}
	c := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", p)
	}}, Timeout: 5 * time.Second}
	do := func(method, path, body string) (int, map[string]any) {
		r, _ := http.NewRequest(method, "http://projects.invalid"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Cirak-Operator", "nevzatcirak")
		resp, err := c.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		var out map[string]any
		_ = json.Unmarshal(b, &out)
		return resp.StatusCode, out
	}
	if code, out := do("POST", "/projects", `{"name":"shyntr","remote":"shyntr/shyntr","idempotency_key":"key-0000-0001"}`); code != 200 || out["replay"] != false {
		t.Fatalf("register: %d %v", code, out)
	}
	if _, ok := pw.reg.Get("shyntr"); !ok {
		t.Fatal("the project is not in the registry")
	}
	// no onboarding service in this process: the onboard template is refused, nothing else exists
	if code, out := do("POST", "/projects/shyntr/onboard", `{"idempotency_key":"key-0000-0002"}`); code != 403 || out["reason"] != "onboarding_disabled" {
		t.Fatalf("onboard: %d %v", code, out)
	}
	for _, tc := range [][2]string{{"GET", "/projects"}, {"GET", "/"}, {"POST", "/mcp"}, {"POST", "/session/opencode/x"}, {"DELETE", "/projects/shyntr"}, {"POST", "/projects/shyntr/delete"}} {
		if code, _ := do(tc[0], tc[1], ""); code != 404 && code != 405 {
			t.Errorf("%s %s: %d", tc[0], tc[1], code)
		}
	}
	s.Close()
	if _, err := os.Lstat(p); err == nil {
		t.Error("the socket file is still there after Close")
	}
	if _, err := c.Get("http://projects.invalid/projects"); err == nil {
		t.Error("the closed socket still answers")
	}
}

// The whole path, with no fake between the gate and the registry: the console gate (a real Unix-socket transport to the projects socket) in front of the
// Bridge's real handler and a real registry. A POST registers; the dashboard socket, which does not exist here, is never dialled.
func TestGateRegistersAProjectThroughTheRealProjectsSocket(t *testing.T) {
	pw := writableWiring(t)
	p := filepath.Join(sockDir(t), "p.sock")
	s, err := openProjectsSocket(psEnv(map[string]string{"CIRAK_CONSOLE_PROJECTS_SOCKET": p}), pw, false)
	if err != nil || s == nil {
		t.Fatalf("open: %v %v", s, err)
	}
	defer s.Close()
	gate, err := console.NewGate(console.Options{
		Hosts: []string{"console.example.test"}, Secret: []byte(strings.Repeat("s", 40)), Identity: console.Identity{User: "nevzatcirak", Email: "n@example.test"},
		SocketPath: filepath.Join(sockDir(t), "no-dashboard.sock"), ProjectsSocketPath: p,
	})
	if err != nil {
		t.Fatal(err)
	}
	post := func(target, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", target, strings.NewReader(body))
		r.Host = "console.example.test"
		r.RemoteAddr = "10.0.0.1:1000"
		for k, v := range map[string]string{console.HeaderGate: strings.Repeat("s", 40), console.HeaderUser: "nevzatcirak", console.HeaderEmail: "n@example.test",
			"Origin": "https://console.example.test", console.HeaderAction: "1", "Content-Type": "application/json", "Sec-Fetch-Site": "same-origin"} {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		gate.ServeHTTP(w, r)
		return w
	}
	w := post("/projects", `{"name":"shyntr","remote":"shyntr/shyntr","idempotency_key":"key-0000-0001"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"replay":false`) {
		t.Fatalf("register through the gate: %d %q", w.Code, w.Body.String())
	}
	if e, ok := pw.reg.Get("shyntr"); !ok || e.State != projects.StateRegistered || e.TrustInstructions {
		t.Fatalf("registry: %+v %v", e, ok)
	}
	// a refusal at the gate never reaches the Bridge; one at the Bridge comes back with its closed code
	if w := post("/projects", `{"name":"x","remote":"shyntr/x","idempotency_key":"key-0000-0002","trust_instructions":true}`); w.Code != 400 {
		t.Errorf("an unknown field: %d", w.Code)
	}
	if w := post("/projects", `{"name":"y","remote":"evil/y","idempotency_key":"key-0000-0003"}`); w.Code != 400 || !strings.Contains(w.Body.String(), `"reason":"remote"`) {
		t.Errorf("a foreign organisation: %d %q", w.Code, w.Body.String())
	}
	if len(pw.reg.List()) != 1 {
		t.Errorf("registry has %d entries, want 1", len(pw.reg.List()))
	}
}
