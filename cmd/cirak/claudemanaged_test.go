//go:build unix

package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Task #1294: the doctor reads Claude Code's managed settings from a fake system directory only (never the real /etc/claude-code).

const managedSecret = "sk-managed-sentinel-value"

func managedTree(t *testing.T, files map[string]string) *managedSettingsFS {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return &managedSettingsFS{dir: dir, readFile: readManagedFile, readDir: readManagedDir}
}

func runManaged(m *managedSettingsFS, worker bool) (*report, string) {
	var buf bytes.Buffer
	rep := &report{out: &buf}
	checkClaudeManagedSettings(rep, m, worker)
	return rep, strings.ReplaceAll(buf.String(), m.dir, "<dir>")
}

func TestClaudeManagedSettingsRows(t *testing.T) {
	rulesOnly := `{"allowManagedPermissionRulesOnly": true}`
	for _, c := range []struct {
		name            string
		files           map[string]string
		worker          bool
		refused, warned int
		want            []string
	}{
		{name: "absent", files: nil, worker: true, want: []string{"ok       claude managed settings: none in <dir>"}},
		{name: "rules only, worker", files: map[string]string{"managed-settings.json": rulesOnly}, worker: true, refused: 1,
			want: []string{"REFUSED  claude managed settings: the worker cannot write: managed settings allow only managed permission rules (allowManagedPermissionRulesOnly true in <dir>/managed-settings.json)"}},
		{name: "rules only, single_user", files: map[string]string{"managed-settings.json": rulesOnly}, warned: 1,
			want: []string{"warning  claude managed settings: allowManagedPermissionRulesOnly true in <dir>/managed-settings.json"}},
		{name: "rules only false", files: map[string]string{"managed-settings.json": `{"allowManagedPermissionRulesOnly": false}`}, worker: true,
			want: []string{"ok       claude managed settings: 1 file(s); allowManagedPermissionRulesOnly is not true"}},
		{name: "rules only not a boolean", files: map[string]string{"managed-settings.json": `{"allowManagedPermissionRulesOnly": "true"}`}, worker: true, warned: 1,
			want: []string{"is not a boolean"}},
		{name: "mcp servers only", files: map[string]string{"managed-settings.json": `{"allowManagedMcpServersOnly": true}`}, worker: true,
			want: []string{"allowManagedMcpServersOnly true in <dir>/managed-settings.json (informational)", "deniedMcpServers, the worker's D81 deny list"}},
		{name: "hooks only", files: map[string]string{"managed-settings.json": `{"allowManagedHooksOnly": true}`}, worker: true,
			want: []string{"allowManagedHooksOnly true in <dir>/managed-settings.json (informational)"}},
		{name: "deny and sandbox: names only", files: map[string]string{"managed-settings.json": `{"permissions": {"deny": ["Bash(curl ` + managedSecret + `)"]}, "sandbox": {"enabled": true, "network": {"allowedDomains": ["` + managedSecret + `"]}}}`}, worker: true,
			want: []string{"permissions.deny is set (informational, names only)", "sandbox keys enabled, network (informational, names only)"}},
		{name: "invalid JSON", files: map[string]string{"managed-settings.json": `{"allowManagedPermissionRulesOnly": true`}, worker: true, warned: 1,
			want: []string{"warning  claude managed settings: <dir>/managed-settings.json is not a valid JSON object"}},
		{name: "a later drop-in sets the key", files: map[string]string{"managed-settings.json": `{"allowManagedPermissionRulesOnly": false}`,
			"managed-settings.d/10-a.json": `{"model": "x"}`, "managed-settings.d/20-b.json": rulesOnly}, worker: true, refused: 1,
			want: []string{"(allowManagedPermissionRulesOnly true in <dir>/managed-settings.d/20-b.json)"}},
		{name: "a later drop-in clears the key", files: map[string]string{"managed-settings.json": rulesOnly,
			"managed-settings.d/10-a.json": rulesOnly, "managed-settings.d/20-b.json": `{"allowManagedPermissionRulesOnly": false}`}, worker: true,
			want: []string{"3 file(s); allowManagedPermissionRulesOnly is not true"}},
		{name: "hidden and non-json drop-ins are ignored", files: map[string]string{"managed-settings.d/.30-hidden.json": rulesOnly,
			"managed-settings.d/40-c.json.bak": rulesOnly, "managed-settings.d/10-a.json": `{}`}, worker: true,
			want: []string{"1 file(s); allowManagedPermissionRulesOnly is not true"}},
		{name: "a drop-in alone", files: map[string]string{"managed-settings.d/50-only.json": rulesOnly}, worker: true, refused: 1,
			want: []string{"managed-settings.d/50-only.json"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			rep, out := runManaged(managedTree(t, c.files), c.worker)
			if rep.refused != c.refused || rep.warnings != c.warned {
				t.Errorf("refused %d warnings %d, want %d %d:\n%s", rep.refused, rep.warnings, c.refused, c.warned, out)
			}
			for _, w := range c.want {
				if !strings.Contains(out, w) {
					t.Errorf("lacks %q:\n%s", w, out)
				}
			}
			if strings.Contains(out, managedSecret) || strings.Contains(out, "curl") || strings.Contains(out, `"x"`) {
				t.Errorf("a value was printed:\n%s", out)
			}
		})
	}
}

// The full output of one host, line by line: the worker refusal, the informational keys, the names, never a value.
func TestClaudeManagedSettingsGolden(t *testing.T) {
	m := managedTree(t, map[string]string{
		"managed-settings.json":             `{"allowManagedPermissionRulesOnly": true, "env": {"ANTHROPIC_API_KEY": "` + managedSecret + `"}, "permissions": {"deny": ["Read(~/.ssh/**)"]}}`,
		"managed-settings.d/10-mcp.json":    `{"allowManagedMcpServersOnly": true, "allowManagedHooksOnly": true, "sandbox": {"enabled": true, "bad key!": 1}}`,
		"managed-settings.d/20-broken.json": `not json`,
	})
	_, out := runManaged(m, true)
	want := "warning  claude managed settings: <dir>/managed-settings.d/20-broken.json is not a valid JSON object; whether Claude Code applies it is unknown (fix or remove it)\n" +
		"REFUSED  claude managed settings: the worker cannot write: managed settings allow only managed permission rules (allowManagedPermissionRulesOnly true in <dir>/managed-settings.json), " +
		"so Claude Code ignores the worker's --allowedTools and --settings allow rules; remove the key (docs/runbooks/ADR-035-S4-live-check.md section 5)\n" +
		"ok       claude managed settings: allowManagedMcpServersOnly true in <dir>/managed-settings.d/10-mcp.json (informational): only the managed MCP allowlist applies; " +
		"deniedMcpServers, the worker's D81 deny list, still merges from every source\n" +
		"ok       claude managed settings: allowManagedHooksOnly true in <dir>/managed-settings.d/10-mcp.json (informational): only the hooks the managed settings deploy run\n" +
		"ok       claude managed settings: permissions.deny is set (informational, names only): its rules apply to every run as well\n" +
		"ok       claude managed settings: sandbox keys enabled, 1 other key(s) (informational, names only)\n"
	if out != want {
		t.Fatalf("output:\n%s\nwant:\n%s", out, want)
	}
}

// A file that cannot be read (a directory in its place) or a drop-in directory that cannot be listed is a warning, never fatal.
func TestClaudeManagedSettingsUnreadableIsAWarning(t *testing.T) {
	m := managedTree(t, map[string]string{"managed-settings.json/x": "{}"})
	m.readDir = func(string) ([]string, error) { return nil, os.ErrPermission }
	rep, out := runManaged(m, true)
	if rep.refused != 0 || rep.warnings != 2 || !strings.Contains(out, "<dir>/managed-settings.json cannot be read") || !strings.Contains(out, "<dir>/managed-settings.d cannot be listed") {
		t.Fatalf("refused %d warnings %d:\n%s", rep.refused, rep.warnings, out)
	}
	big := managedTree(t, map[string]string{"managed-settings.json": `{"a":"` + strings.Repeat("x", maxManagedSettingsBytes) + `"}`})
	if rep, out := runManaged(big, true); rep.warnings != 1 || !strings.Contains(out, "larger than") {
		t.Fatalf("an oversize file: warnings %d:\n%s", rep.warnings, out)
	}
}

// The doctor's single_user hook runs the check (with the worker flag from harness.claude.worker_roots), and only in single_user.
func TestDoctorSingleUserRunsTheManagedSettingsCheck(t *testing.T) {
	m := managedTree(t, map[string]string{"managed-settings.json": `{"allowManagedPermissionRulesOnly": true}`})
	env := map[string]string{"CIRAK_CLAUDE_MODE": "single_user", "CIRAK_CLAUDE_WORKER_ROOTS": "/srv/w"}
	run := func() (*report, string) {
		var buf bytes.Buffer
		rep := &report{out: &buf}
		checkClaudeSingleUserHost(rep, func(k string) string { return env[k] }, doctorDeps{uid: fakeUID, claudeManaged: m})
		return rep, buf.String()
	}
	if rep, out := run(); rep.refused == 0 || !strings.Contains(out, "the worker cannot write") {
		t.Fatalf("worker profile: refused %d:\n%s", rep.refused, out)
	}
	delete(env, "CIRAK_CLAUDE_WORKER_ROOTS")
	if rep, out := run(); rep.refused != 0 || !strings.Contains(out, "warning  claude managed settings: allowManagedPermissionRulesOnly true") {
		t.Fatalf("single_user: refused %d:\n%s", rep.refused, out)
	}
	delete(env, "CIRAK_CLAUDE_MODE")
	if _, out := run(); strings.Contains(out, "managed settings") {
		t.Fatalf("not single_user:\n%s", out)
	}
}

// Production reads the documented system directory of the platform; the test never reads it.
func TestManagedSettingsProductionDirectory(t *testing.T) {
	for goos, want := range map[string]string{"linux": "/etc/claude-code", "darwin": "/Library/Application Support/ClaudeCode", "windows": `C:\Program Files\ClaudeCode`} {
		if got := managedSettingsDir(goos); got != want {
			t.Errorf("%s: %q, want %q", goos, got, want)
		}
	}
	d := productionDoctorDeps(func(string) string { return "" }, nil, io.Discard, io.Discard)
	if d.claudeManaged == nil || d.claudeManaged.dir != managedSettingsDir(runtime.GOOS) || d.claudeManaged.readFile == nil || d.claudeManaged.readDir == nil {
		t.Fatalf("production deps: %+v", d.claudeManaged)
	}
}
