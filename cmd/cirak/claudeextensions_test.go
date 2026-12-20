package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/claudewire"
)

func clExtDeps(t *testing.T, stdin string, env map[string]string) (claudeExtDeps, *bytes.Buffer, *bytes.Buffer, claudewire.ExtensionStore) {
	t.Helper()
	home := t.TempDir()
	state := filepath.Join(home, "state")
	sys := map[string]string{"XDG_STATE_HOME": state}
	var out, errb bytes.Buffer
	d := claudeExtDeps{env: func(k string) string { return env[k] }, sys: func(k string) string { return sys[k] }, home: home, uid: os.Geteuid(),
		stdin: strings.NewReader(stdin), stdout: &out, stderr: &errb}
	return d, &out, &errb, claudewire.ExtensionStore{Dir: filepath.Join(state, "cirak", "claude-worker-extensions"), UID: os.Geteuid()}
}

var accountOn = map[string]string{"CIRAK_CLAUDE_WORKER_ACCOUNT_EXTENSIONS": "1"}

func TestClaudeExtensionsApproveNeedsTheTypedConfirmation(t *testing.T) {
	for _, in := range []string{"", "\n", "yes\n", "approve wb extra\n", "approve wa\n", "APPROVE WB\n"} {
		d, out, _, st := clExtDeps(t, in, accountOn)
		if err := st.Save("wb", true, claudecode.ExtensionSet{Version: 1, Plugins: []string{"design"}, MCP: []string{"claude.ai Gmail"}}); err != nil {
			t.Fatal(err)
		}
		if code := runClaudeExtensions([]string{"approve", "wb"}, d); code != 1 {
			t.Errorf("input %q: exit %d, want 1\n%s", in, code, out)
		}
		if _, found, _ := st.Load("wb", false); found {
			t.Errorf("input %q: the approved set was written without the confirmation", in)
		}
	}
	d, out, _, st := clExtDeps(t, "approve wb\n", accountOn)
	if err := st.Save("wb", true, claudecode.ExtensionSet{Version: 1, Plugins: []string{"design"}, MCP: []string{"claude.ai Gmail", "claude.ai CIRAK MCP", "claude.ai Indeed"}}); err != nil {
		t.Fatal(err)
	}
	if code := runClaudeExtensions([]string{"approve", "wb"}, d); code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	got, found, err := st.Load("wb", false)
	if err != nil || !found || strings.Join(got.MCP, ",") != "claude.ai Gmail" || strings.Join(got.Plugins, ",") != "design" {
		t.Fatalf("approved %v %v %v: the Cirak connector and the noise connector must never be approved", got, found, err)
	}
	for _, w := range []string{"new plugin: design", "new MCP server: claude.ai Gmail", "denied, never approved: claude.ai CIRAK MCP", "denied, never approved: claude.ai Indeed"} {
		if !strings.Contains(out.String(), w) {
			t.Errorf("the diff lacks %q:\n%s", w, out)
		}
	}
}

func TestClaudeExtensionsShowWritesNothingAndOffRefusesApprove(t *testing.T) {
	d, out, _, st := clExtDeps(t, "approve wb\n", accountOn)
	_ = st.Save("wb", true, claudecode.ExtensionSet{Version: 1, Plugins: []string{"design"}})
	if code := runClaudeExtensions([]string{"show", "wb"}, d); code != 0 || !strings.Contains(out.String(), "new plugin: design") {
		t.Fatalf("show: %d\n%s", code, out)
	}
	if _, found, _ := st.Load("wb", false); found {
		t.Error("show wrote the approved set")
	}
	d, _, errb, st := clExtDeps(t, "approve wb\n", nil)
	_ = st.Save("wb", true, claudecode.ExtensionSet{Version: 1, Plugins: []string{"design"}})
	if code := runClaudeExtensions([]string{"approve", "wb"}, d); code != 1 || !strings.Contains(errb.String(), "off") {
		t.Errorf("approve with the opt-in off: %d %q", code, errb)
	}
	if _, found, _ := st.Load("wb", false); found {
		t.Error("approve wrote with the opt-in off")
	}
	d, _, errb, _ = clExtDeps(t, "approve wb\n", accountOn)
	if code := runClaudeExtensions([]string{"approve", "wb"}, d); code != 1 || !strings.Contains(errb.String(), "nothing to approve") {
		t.Errorf("approve with nothing observed: %d %q", code, errb)
	}
}

func TestClaudeExtensionsUsageAndWorkerNames(t *testing.T) {
	for _, args := range [][]string{nil, {"show"}, {"show", "../x"}, {"approve", "UPPER"}, {"list", "wb"}, {"show", "wb", "extra"}} {
		d, _, errb, _ := clExtDeps(t, "", nil)
		if code := runClaudeExtensions(args, d); code != 2 || !strings.Contains(errb.String(), "usage") {
			t.Errorf("%v: %d", args, code)
		}
	}
}

func TestClaudeWorkerExtensionsConfig(t *testing.T) {
	on, deny, err := claudeWorkerExtensions(func(string) string { return "" })
	if err != nil || on || len(deny) != len(claudecode.DefaultMCPDeny) {
		t.Fatalf("defaults: %v %v %v", on, deny, err)
	}
	for _, bad := range []string{"a,a", "A,a", strings.Repeat("x", 65), "bad\x01name", " pad"} {
		if _, _, err := claudeWorkerExtensions(func(k string) string {
			if k == "CIRAK_CLAUDE_WORKER_MCP_DENY" {
				return bad
			}
			return ""
		}); err == nil {
			t.Errorf("deny list %q accepted", bad)
		}
	}
	if _, _, err := claudeWorkerExtensions(func(k string) string {
		if k == "CIRAK_CLAUDE_WORKER_ACCOUNT_EXTENSIONS" {
			return "maybe"
		}
		return ""
	}); err == nil {
		t.Error("a non-boolean opt-in was accepted")
	}
}

// Live S4 (rc.14): the six builtin plugins every start reports are shown as builtin, never as "new plugin", and they alone make nothing to approve. The approval
// still writes the observed names (the approved file keeps them, as before).
func TestClaudeExtensionsShowsTheBuiltinPluginsAsBuiltin(t *testing.T) {
	d, out, _, st := clExtDeps(t, "approve wb\n", accountOn)
	obs := append(append([]string{}, claudecode.BuiltinBaseline...), "design")
	if err := st.Save("wb", true, claudecode.ExtensionSet{Version: 1, Plugins: obs}); err != nil {
		t.Fatal(err)
	}
	if code := runClaudeExtensions([]string{"show", "wb"}, d); code != 0 {
		t.Fatalf("show %d\n%s", code, out)
	}
	for _, b := range claudecode.BuiltinBaseline {
		if strings.Contains(out.String(), "new plugin: "+b) {
			t.Errorf("builtin %s is listed as new:\n%s", b, out)
		}
		if !strings.Contains(out.String(), "builtin plugin (no approval needed): "+b) {
			t.Errorf("builtin %s is not listed as builtin:\n%s", b, out)
		}
	}
	if !strings.Contains(out.String(), "new plugin: design") {
		t.Errorf("a real new plugin is not listed:\n%s", out)
	}
	// builtins alone: nothing to approve, nothing written
	d, out, _, st = clExtDeps(t, "approve wb\n", accountOn)
	if err := st.Save("wb", true, claudecode.ExtensionSet{Version: 1, Plugins: append([]string{}, claudecode.BuiltinBaseline...)}); err != nil {
		t.Fatal(err)
	}
	if code := runClaudeExtensions([]string{"approve", "wb"}, d); code != 0 || !strings.Contains(out.String(), "already equals") {
		t.Fatalf("builtins only: %d\n%s", code, out)
	}
	if _, found, _ := st.Load("wb", false); found {
		t.Error("an approval of builtins alone wrote the approved set")
	}
	// beside a real change the approval records the builtins with it
	d, out, _, st = clExtDeps(t, "approve wb\n", accountOn)
	if err := st.Save("wb", true, claudecode.ExtensionSet{Version: 1, Plugins: obs}); err != nil {
		t.Fatal(err)
	}
	if code := runClaudeExtensions([]string{"approve", "wb"}, d); code != 0 {
		t.Fatalf("approve %d\n%s", code, out)
	}
	if got, _, _ := st.Load("wb", false); len(got.Plugins) != len(obs) {
		t.Errorf("approved %v", got.Plugins)
	}
}
