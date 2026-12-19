//go:build unix

package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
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
		{name: "absent", files: nil, worker: true, want: []string{"ok       claude managed settings: no managed settings file in \"<dir>\" (file sources only: macOS MDM and Windows registry policies are not read)"}},
		{name: "rules only, worker", files: map[string]string{"managed-settings.json": rulesOnly}, worker: true, refused: 1,
			want: []string{"REFUSED  claude managed settings: the worker cannot write: managed settings allow only managed permission rules (allowManagedPermissionRulesOnly true in \"<dir>/managed-settings.json\")"}},
		{name: "rules only, single_user", files: map[string]string{"managed-settings.json": rulesOnly}, warned: 1,
			want: []string{"warning  claude managed settings: allowManagedPermissionRulesOnly true in \"<dir>/managed-settings.json\""}},
		{name: "rules only false", files: map[string]string{"managed-settings.json": `{"allowManagedPermissionRulesOnly": false}`}, worker: true,
			want: []string{"ok       claude managed settings: 1 file(s); allowManagedPermissionRulesOnly is not true"}},
		{name: "rules only not a boolean", files: map[string]string{"managed-settings.json": `{"allowManagedPermissionRulesOnly": "true"}`}, worker: true, warned: 1,
			want: []string{"is not a boolean"}},
		{name: "mcp servers only", files: map[string]string{"managed-settings.json": `{"allowManagedMcpServersOnly": true}`}, worker: true,
			want: []string{"allowManagedMcpServersOnly true in \"<dir>/managed-settings.json\" (informational)", "deniedMcpServers, the worker's D81 deny list"}},
		{name: "hooks only", files: map[string]string{"managed-settings.json": `{"allowManagedHooksOnly": true}`}, worker: true,
			want: []string{"allowManagedHooksOnly true in \"<dir>/managed-settings.json\" (informational)"}},
		{name: "deny and sandbox: names only", files: map[string]string{"managed-settings.json": `{"permissions": {"deny": ["Bash(curl ` + managedSecret + `)"]}, "sandbox": {"enabled": true, "network": {"allowedDomains": ["` + managedSecret + `"]}}}`}, worker: true,
			want: []string{"permissions.deny is set (informational, names only)", "sandbox keys enabled, network (informational, names only)"}},
		{name: "invalid JSON", files: map[string]string{"managed-settings.json": `{"allowManagedPermissionRulesOnly": true`}, worker: true, warned: 1,
			want: []string{"warning  claude managed settings: \"<dir>/managed-settings.json\" is not a valid JSON object"}},
		{name: "a later drop-in sets the key", files: map[string]string{"managed-settings.json": `{"allowManagedPermissionRulesOnly": false}`,
			"managed-settings.d/10-a.json": `{"model": "x"}`, "managed-settings.d/20-b.json": rulesOnly}, worker: true, refused: 1,
			want: []string{"(allowManagedPermissionRulesOnly true in \"<dir>/managed-settings.d/20-b.json\")"}},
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
	want := "warning  claude managed settings: \"<dir>/managed-settings.d/20-broken.json\" is not a valid JSON object; whether Claude Code applies it is unknown (fix or remove it)\n" +
		"REFUSED  claude managed settings: the worker cannot write: managed settings allow only managed permission rules (allowManagedPermissionRulesOnly true in \"<dir>/managed-settings.json\"), " +
		"so Claude Code ignores the worker's --allowedTools and --settings allow rules; remove the key (docs/runbooks/ADR-035-S4-live-check.md section 5)\n" +
		"         fix, run as root: remove the key from the managed settings file, after a backup that keeps owner and mode; Claude Code then applies the worker's allow rules again\n" +
		"           cp -p <dir>/managed-settings.json <dir>/managed-settings.json.bak\n" +
		"           jq 'del(.allowManagedPermissionRulesOnly)' <dir>/managed-settings.json > <dir>/managed-settings.json.new && chmod --reference=<dir>/managed-settings.json <dir>/managed-settings.json.new && mv <dir>/managed-settings.json.new <dir>/managed-settings.json\n" +
		"ok       claude managed settings: allowManagedMcpServersOnly true in \"<dir>/managed-settings.d/10-mcp.json\" (informational): only the managed MCP allowlist applies; " +
		"deniedMcpServers, the worker's D81 deny list, still merges from every source\n" +
		"ok       claude managed settings: allowManagedHooksOnly true in \"<dir>/managed-settings.d/10-mcp.json\" (informational): only the hooks the managed settings deploy run\n" +
		"ok       claude managed settings: permissions.deny is set (informational, names only): its rules apply to every run as well\n" +
		"ok       claude managed settings: sandbox keys enabled, 1 other key(s) (informational, names only)\n"
	if out != want {
		t.Fatalf("output:\n%s\nwant:\n%s", out, want)
	}
}

// A directory in place of a file, a file that cannot be read or a drop-in directory that cannot be listed is a warning, never fatal.
func TestClaudeManagedSettingsUnreadableIsAWarning(t *testing.T) {
	m := managedTree(t, map[string]string{"managed-settings.json/x": "{}"})
	m.readDir = func(string) ([]string, error) { return nil, os.ErrPermission }
	rep, out := runManaged(m, true)
	if rep.refused != 0 || rep.warnings != 2 || !strings.Contains(out, `"<dir>/managed-settings.json" is not a regular file`) || !strings.Contains(out, `"<dir>/managed-settings.d" cannot be listed`) {
		t.Fatalf("refused %d warnings %d:\n%s", rep.refused, rep.warnings, out)
	}
	denied := managedTree(t, map[string]string{"managed-settings.json": `{}`})
	denied.readFile = func(string) ([]byte, error) { return nil, os.ErrPermission }
	if rep, out := runManaged(denied, true); rep.warnings != 1 || !strings.Contains(out, `"<dir>/managed-settings.json" cannot be read`) {
		t.Fatalf("an unreadable file: warnings %d:\n%s", rep.warnings, out)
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

// Review #1298 N1: a FIFO named like a managed file (managed-settings.json, a drop-in, or the drop-in directory itself) is reported as not a
// regular file (or not a directory), never opened for a blocking read: the doctor must not hang.
func TestClaudeManagedSettingsFIFOIsAWarningNotAHang(t *testing.T) {
	for _, c := range []struct{ name, fifo, want string }{
		{"the base file", "managed-settings.json", `"<dir>/managed-settings.json" is not a regular file`},
		{"a drop-in", "managed-settings.d/10-a.json", `"<dir>/managed-settings.d/10-a.json" is not a regular file`},
		{"the drop-in directory", "managed-settings.d", `"<dir>/managed-settings.d" is not a directory`},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := managedTree(t, map[string]string{"managed-settings.d/.keep": ""})
			p := filepath.Join(m.dir, c.fifo)
			if err := os.RemoveAll(p); err != nil {
				t.Fatal(err)
			}
			if err := syscall.Mkfifo(p, 0o644); err != nil {
				t.Skipf("mkfifo: %v", err)
			}
			type res struct {
				rep *report
				out string
			}
			done := make(chan res, 1)
			go func() { r, o := runManaged(m, true); done <- res{r, o} }()
			select {
			case r := <-done:
				if r.rep.refused != 0 || r.rep.warnings != 1 || !strings.Contains(r.out, c.want) {
					t.Fatalf("refused %d warnings %d:\n%s", r.rep.refused, r.rep.warnings, r.out)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("the check hangs on a FIFO")
			}
		})
	}
}

// A symbolic link to a regular file is followed (whether Claude Code follows one is UNVERIFIED); a link to a FIFO is not a regular file.
func TestClaudeManagedSettingsSymlinks(t *testing.T) {
	m := managedTree(t, map[string]string{"real.json": `{"allowManagedPermissionRulesOnly": true}`})
	if err := os.Symlink(filepath.Join(m.dir, "real.json"), filepath.Join(m.dir, "managed-settings.json")); err != nil {
		t.Fatal(err)
	}
	if rep, out := runManaged(m, true); rep.refused != 1 {
		t.Fatalf("a link to a regular file: refused %d:\n%s", rep.refused, out)
	}
	m2 := managedTree(t, nil)
	if err := syscall.Mkfifo(filepath.Join(m2.dir, "pipe"), 0o644); err != nil {
		t.Skipf("mkfifo: %v", err)
	}
	if err := os.Symlink(filepath.Join(m2.dir, "pipe"), filepath.Join(m2.dir, "managed-settings.json")); err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 1)
	go func() { _, out := runManaged(m2, true); done <- out }()
	select {
	case out := <-done:
		if !strings.Contains(out, "is not a regular file") {
			t.Fatalf("a link to a FIFO:\n%s", out)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the check hangs on a link to a FIFO")
	}
}

// Review #1298 N2: a path is printed quoted, so a control byte in a file name never reaches the terminal.
func TestClaudeManagedSettingsQuotesPaths(t *testing.T) {
	m := managedTree(t, map[string]string{"managed-settings.d/a\x1b[2Jb.json": `not json`})
	_, out := runManaged(m, true)
	if strings.Contains(out, "\x1b") || !strings.Contains(out, `"<dir>/managed-settings.d/a\x1b[2Jb.json" is not a valid JSON object`) {
		t.Fatalf("output %q", out)
	}
}
