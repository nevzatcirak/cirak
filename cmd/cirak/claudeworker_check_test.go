//go:build unix

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/claudewire"
)

// ADR-035 slice S2 (D61): `config check` (and the start, through the same function) for harness.claude.worker_roots,
// worker_egress and the limits.claude_worker_* keys.

type wkCheck struct {
	*csCheck
	lifecycle, rootA, rootB, lcFile string
}

func newWKCheck(t *testing.T) *wkCheck {
	t.Helper()
	c := &wkCheck{csCheck: newCSCheck(t)}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c.lifecycle = filepath.Join(base, "srv", "workers")
	c.rootA, c.rootB = filepath.Join(c.lifecycle, "a"), filepath.Join(c.lifecycle, "b")
	for _, d := range []string{c.rootA, c.rootB, filepath.Join(base, "etc")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	c.lcFile = filepath.Join(base, "etc", "lifecycle.json")
	c.writeLifecycle(t, c.lifecycle)
	c.roots = append(c.roots, filepath.Join(base, "srv"))
	home := c.f.home
	c.env["CIRAK_CLAUDE_WORKER_ROOTS"] = c.rootA + ":" + c.rootB
	c.env["CIRAK_CLAUDE_WORKER_EGRESS"] = "github.com,api.github.com,codeload.github.com,proxy.golang.org,sum.golang.org"
	c.env["CIRAK_LIFECYCLE_CONFIG"] = c.lcFile
	c.env["CIRAK_CLAUDE_DENY_PATHS"] = filepath.Join(home, ".config/opencode") + ":" + filepath.Join(home, ".local/share/opencode")
	return c
}

func (c *wkCheck) writeLifecycle(t *testing.T, root string) {
	t.Helper()
	body := fmt.Sprintf(`{"roots":[{"path":%q,"modes":["create"],"max_depth":1}]}`, root)
	if err := os.WriteFile(c.lcFile, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(c.lcFile, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestWorkerConfigBaselineIsValidAndPrinted(t *testing.T) {
	c := newWKCheck(t)
	n, out := c.run()
	if n != 0 || !strings.Contains(out, "harness.claude.worker_roots") || !strings.Contains(out, c.rootB) {
		t.Fatalf("baseline refused or not printed (%d):\n%s", n, out)
	}
	wc, err := claudeWorkerConfig(func(k string) string { return c.env[k] }, c.sys, c.f.home, c.uid, c.roots, claudeDenyList(func(k string) string { return c.env[k] }, c.sys, c.f.home, c.cfg))
	if err != nil || wc == nil {
		t.Fatalf("config %+v, %v", wc, err)
	}
	if wc.Lifecycle != c.lifecycle || len(wc.OpenCode) != 2 || len(wc.Egress) != 5 || !strings.HasSuffix(wc.ConfigBase, "/cirak/claude-worker") ||
		!strings.HasSuffix(wc.RecordDir, "/cirak/claude-worker-created") || wc.MaxTurns != 0 || wc.RunMax != 0 {
		t.Fatalf("resolved %+v", wc)
	}
	// absent worker_roots: no worker profile at all
	delete(c.env, "CIRAK_CLAUDE_WORKER_ROOTS")
	delete(c.env, "CIRAK_CLAUDE_WORKER_EGRESS")
	if wc, err := claudeWorkerConfig(func(k string) string { return c.env[k] }, c.sys, c.f.home, c.uid, c.roots, nil); wc != nil || err != nil {
		t.Fatalf("without worker_roots: %+v %v", wc, err)
	}
}

func TestWorkerConfigRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		mod  func(t *testing.T, c *wkCheck)
		want string
	}{
		"outside acl.roots": {func(t *testing.T, c *wkCheck) { c.roots = c.roots[:1] }, "outside every acl.roots root"},
		"overlaps a protected path": {func(t *testing.T, c *wkCheck) {
			c.env["CIRAK_CLAUDE_DENY_PATHS"] += ":" + filepath.Join(c.rootB, "secret")
		}, "overlaps a protected path"},
		"glob character": {func(t *testing.T, c *wkCheck) { c.env["CIRAK_CLAUDE_WORKER_ROOTS"] = c.rootA + "*" }, "worker_path_charset"},
		"space": {func(t *testing.T, c *wkCheck) {
			p := filepath.Join(c.lifecycle, "b c")
			_ = os.MkdirAll(p, 0o755)
			c.env["CIRAK_CLAUDE_WORKER_ROOTS"] = p
		}, "worker_path_charset"},
		"comma": {func(t *testing.T, c *wkCheck) {
			p := filepath.Join(c.lifecycle, "b,c")
			_ = os.MkdirAll(p, 0o755)
			c.env["CIRAK_CLAUDE_WORKER_ROOTS"] = p
		}, "worker_path_charset"},
		"symlinked spelling": {func(t *testing.T, c *wkCheck) {
			alias := filepath.Join(c.lifecycle, "x")
			if err := os.Symlink(c.rootB, alias); err != nil {
				t.Fatal(err)
			}
			c.env["CIRAK_CLAUDE_WORKER_ROOTS"] = alias
		}, "must be canonical"},
		"missing root": {func(t *testing.T, c *wkCheck) { c.env["CIRAK_CLAUDE_WORKER_ROOTS"] = filepath.Join(c.lifecycle, "zz") }, "must be canonical"},
		"name over 8": {func(t *testing.T, c *wkCheck) {
			c.env["CIRAK_CLAUDE_WORKER_ROOTS"] = mkdirOK(t, filepath.Join(c.lifecycle, "abcdefghi"))
		}, "1 to 8 characters"},
		"two parents": {func(t *testing.T, c *wkCheck) {
			c.env["CIRAK_CLAUDE_WORKER_ROOTS"] += ":" + mkdirOK(t, filepath.Join(c.rootA, "n"))
		}, "direct children of one lifecycle root"},
		"not a lifecycle":  {func(t *testing.T, c *wkCheck) { c.writeLifecycle(t, c.rootA) }, "is not a lifecycle root"},
		"no lifecycle":     {func(t *testing.T, c *wkCheck) { delete(c.env, "CIRAK_LIFECYCLE_CONFIG") }, "needs lifecycle.config_file"},
		"egress scheme":    {func(t *testing.T, c *wkCheck) { c.env["CIRAK_CLAUDE_WORKER_EGRESS"] = "https://github.com" }, "worker_egress"},
		"egress wildcard":  {func(t *testing.T, c *wkCheck) { c.env["CIRAK_CLAUDE_WORKER_EGRESS"] = "*.github.com" }, "worker_egress"},
		"egress port":      {func(t *testing.T, c *wkCheck) { c.env["CIRAK_CLAUDE_WORKER_EGRESS"] = "github.com:443" }, "worker_egress"},
		"egress over 32":   {func(t *testing.T, c *wkCheck) { c.env["CIRAK_CLAUDE_WORKER_EGRESS"] = manyHosts(33) }, "more than 32"},
		"run max over 24h": {func(t *testing.T, c *wkCheck) { c.env["CIRAK_CLAUDE_WORKER_RUN_MAX"] = "24h1m" }, "claude_worker_run_max"},
		"run max garbage":  {func(t *testing.T, c *wkCheck) { c.env["CIRAK_CLAUDE_WORKER_RUN_MAX"] = "soon" }, "claude_worker_run_max"},
		"turns 1001":       {func(t *testing.T, c *wkCheck) { c.env["CIRAK_CLAUDE_WORKER_MAX_TURNS"] = "1001" }, "claude_worker_max_turns"},
		"bad budget":       {func(t *testing.T, c *wkCheck) { c.env["CIRAK_CLAUDE_WORKER_MAX_BUDGET_USD"] = "lots" }, "claude_worker_max_budget_usd"},
		"bad min free":     {func(t *testing.T, c *wkCheck) { c.env["CIRAK_CLAUDE_WORKER_MIN_FREE"] = "0" }, "claude_worker_min_free"},
		"OpenCode unknown": {func(t *testing.T, c *wkCheck) { delete(c.env, "CIRAK_CLAUDE_DENY_PATHS") }, "run `cirak init`"},
		"egress alone": {func(t *testing.T, c *wkCheck) {
			delete(c.env, "CIRAK_CLAUDE_WORKER_ROOTS")
		}, "only together with harness.claude.worker_roots"},
	} {
		t.Run(strings.ReplaceAll(name, " ", "_"), func(t *testing.T) {
			c := newWKCheck(t)
			tc.mod(t, c)
			c.mustRefuse(t, tc.want)
		})
	}
	// uid 0 and two_user: the worker keys are refused there too
	c := newWKCheck(t)
	if _, err := claudeWorkerConfig(func(k string) string { return c.env[k] }, c.sys, c.f.home, 0, c.roots, nil); err == nil {
		t.Error("worker_roots accepted for uid 0")
	}
	stray := map[string]string{"CIRAK_CLAUDE_WORKER_ROOTS": c.rootB}
	if err := claudeStrayKeys(func(k string) string { return stray[k] }); err == nil || !strings.Contains(err.Error(), "CIRAK_CLAUDE_WORKER_ROOTS") {
		t.Errorf("two_user with worker_roots = %v", err)
	}
	c.env["CIRAK_CLAUDE_WORKER_EGRESS"] = manyHosts(32)
	if n, out := c.run(); n != 0 {
		t.Errorf("32 egress hosts refused:\n%s", out)
	}
	c.env["CIRAK_CLAUDE_WORKER_EGRESS"] = ""
	if n, out := c.run(); n != 0 {
		t.Errorf("an empty egress list refused:\n%s", out)
	}
}

func mkdirOK(t *testing.T, p string) string {
	t.Helper()
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func manyHosts(n int) string {
	var out []string
	for i := 0; i < n; i++ {
		out = append(out, fmt.Sprintf("h%d.example.org", i))
	}
	return strings.Join(out, ",")
}

// #1055 P2: while worker_roots is set, config check (and doctor, which runs the same check) warns that the S4 probes and the
// sandbox helper are not verified; it is a warning, never a refusal, and it is absent without worker_roots.
func TestWorkerConfigWarnsThatS4IsNotVerified(t *testing.T) {
	c := newWKCheck(t)
	n, out := c.run()
	if n != 0 || !strings.Contains(out, "the sandbox helper and the S4 probes are not verified") || !strings.Contains(out, "does not ship before S4") ||
		!strings.Contains(out, "means no network") {
		t.Fatalf("no S4 warning (%d refusals):\n%s", n, out)
	}
	delete(c.env, "CIRAK_CLAUDE_WORKER_ROOTS")
	delete(c.env, "CIRAK_CLAUDE_WORKER_EGRESS")
	if _, out := c.run(); strings.Contains(out, "S4 probes") {
		t.Fatalf("the S4 warning without worker_roots:\n%s", out)
	}
}

// #1055 P3: an entry under the lifecycle root (or its .gh) whose name cannot be rendered is named in a warning (every worker start
// refuses until it is renamed); a renderable name gives no warning.
func TestWorkerConfigNamesAnUnrenderableLifecycleEntry(t *testing.T) {
	c := newWKCheck(t)
	mkdirOK(t, filepath.Join(c.lifecycle, "README.md.d"))
	if _, out := c.run(); strings.Contains(out, "every worker start refuses") {
		t.Fatalf("a renderable name warned:\n%s", out)
	}
	mkdirOK(t, filepath.Join(c.lifecycle, "notes (old)"))
	n, out := c.run()
	if n != 0 || !strings.Contains(out, `every worker start refuses: the entry "notes (old)" under the lifecycle root`) || strings.Contains(out, c.lifecycle+"/notes") {
		t.Fatalf("the lifecycle entry is not named (%d refusals):\n%s", n, out)
	}
	if err := os.Remove(filepath.Join(c.lifecycle, "notes (old)")); err != nil {
		t.Fatal(err)
	}
	mkdirOK(t, filepath.Join(c.lifecycle, ".gh", "lost+found"))
	n, out = c.run()
	if n != 0 || !strings.Contains(out, `every worker start refuses: the entry "lost+found" under the credential directory .gh`) {
		t.Fatalf("the credential entry is not named (%d refusals):\n%s", n, out)
	}
}

// #1263 P3-2 (doctor and config check): the policy `claudeWorkerPolicy` builds refuses the same overlap as the start.
func TestClaudeWorkerPolicyRefusesARootOverlappingTheExtensionsDir(t *testing.T) {
	wc := &claudewire.WorkerConfig{Roots: []string{"/srv/w/a"}, Lifecycle: "/srv/w", ConfigBase: "/home/u/.local/state/cirak/claude-worker",
		ExtensionsDir: "/srv/w/a/ext", OpenCode: []string{"/home/u/.config/opencode"}}
	if err := claudeWorkerPolicy("/home/u", nil, wc).Check(); err == nil || !strings.Contains(err.Error(), "approved-extension directory") {
		t.Errorf("a root containing the directory: %v", err)
	}
	wc.ExtensionsDir = "/home/u/.local/state/cirak/claude-worker-extensions"
	if err := claudeWorkerPolicy("/home/u", nil, wc).Check(); err != nil {
		t.Errorf("a separate directory: %v", err)
	}
}

// Task #1307: with the D81 opt-in on, the check says that claude.ai sync and connectors are allowed for worker runs; with it off it says nothing of the kind.
func TestWorkerConfigSaysAccountExtensionsAllowSync(t *testing.T) {
	c := newWKCheck(t)
	if _, out := c.run(); strings.Contains(out, "account extensions on") {
		t.Fatalf("the sync line with the opt-in off:\n%s", out)
	}
	c.env["CIRAK_CLAUDE_WORKER_ACCOUNT_EXTENSIONS"] = "1"
	if n, out := c.run(); n != 0 || !strings.Contains(out, "account extensions on: claude.ai plugin sync is allowed for worker runs") || !strings.Contains(out, "connectors stay blocked by --strict-mcp-config") {
		t.Fatalf("no sync line (%d refusals):\n%s", n, out)
	}
}

// D88 (live probe u): the doctor line states what was verified, not "UNVERIFIED": telemetry is allowed for these runs because DISABLE_TELEMETRY=1 alone stopped
// the plugin sync; the other three switches are still named as switched off.
func TestAccountExtensionsLineStatesTheVerifiedTelemetryDecision(t *testing.T) {
	c := newWKCheck(t)
	c.env["CIRAK_CLAUDE_WORKER_ACCOUNT_EXTENSIONS"] = "1"
	n, out := c.run()
	if n != 0 {
		t.Fatalf("%d refusals:\n%s", n, out)
	}
	var line string
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "account extensions on") {
			line = l
		}
	}
	if line == "" {
		t.Fatalf("no sync line:\n%s", out)
	}
	for _, want := range []string{"telemetry is allowed for these runs because it carries the plugin sync", "D88", "error reporting, the feedback command and the survey are switched off one by one"} {
		if !strings.Contains(line, want) {
			t.Errorf("the line lacks %q: %s", want, line)
		}
	}
	for _, bad := range []string{"UNVERIFIED", "DESIGN-QUESTION B", "may also stop feature-flag fetching"} {
		if strings.Contains(line, bad) {
			t.Errorf("the line still says %q: %s", bad, line)
		}
	}
}

// Task #1333 (review #1330 P2-1): while --strict-mcp-config stays in the worker argv, no doctor line may promise that claude.ai
// connectors load; every line that names connectors must say they are blocked or point to the line that does.
func TestNoDoctorLinePromisesConnectorsWhileStrictMCPConfigStays(t *testing.T) {
	c := newWKCheck(t)
	c.env["CIRAK_CLAUDE_WORKER_ACCOUNT_EXTENSIONS"] = "1"
	n, out := c.run()
	if n != 0 {
		t.Fatalf("%d refusals:\n%s", n, out)
	}
	for _, l := range strings.Split(out, "\n") {
		low := strings.ToLower(l)
		if !strings.Contains(low, "connector") {
			continue
		}
		if strings.Contains(low, "connectors load") || strings.Contains(low, "and claude.ai connectors load") {
			t.Errorf("a doctor line promises connectors: %s", l)
		}
		if strings.Contains(low, "worker_account_extensions (d81)") && !strings.Contains(low, "claude.ai connectors: see below") {
			t.Errorf("the D81 line must send the reader to the connector statement: %s", l)
		}
	}
	if !strings.Contains(out, "claude.ai connectors stay blocked by --strict-mcp-config") {
		t.Errorf("the line that says connectors are blocked is missing:\n%s", out)
	}
}
