package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// D78: console.agent_workspaces is validated by the start and by `cirak config check` the same way.
func TestAgentWorkspacesStartAndCheckAgree(t *testing.T) {
	env, _ := lcEnv(t, "")
	lc := env("CIRAK_LIFECYCLE_CONFIG")
	b, err := os.ReadFile(lc)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, `"path":"`) + len(`"path":"`)
	lroot := s[i : i+strings.Index(s[i:], `"`)]
	with := func(v string) func(string) string {
		return func(k string) string {
			if k == envAgentWorkspaces {
				return v
			}
			return env(k)
		}
	}
	good := `[{"path":"` + lroot + `/c","label":"Worker C"}]`
	cases := map[string]string{
		"outside the lifecycle roots": `[{"path":"/nowhere/else","label":"X"}]`,
		"not JSON":                    `nope`,
		"duplicate":                   `[{"path":"` + lroot + `/c","label":"A"},{"path":"` + lroot + `/c","label":"B"}]`,
	}
	for name, v := range cases {
		var out strings.Builder
		rep := &report{out: &out}
		checkAgentWorkspaces(rep, with(v), os.Geteuid())
		if rep.refused != 1 {
			t.Errorf("%s: check refused %d: %q", name, rep.refused, out.String())
		}
		if _, err := agentWorkspacesFromEnv(with(v), os.Geteuid()); err == nil {
			t.Errorf("%s: the start accepted it", name)
		}
	}
	var out strings.Builder
	rep := &report{out: &out}
	checkAgentWorkspaces(rep, with(good), os.Geteuid())
	if rep.refused != 0 || !strings.Contains(out.String(), "1 agent workspace") {
		t.Errorf("valid list: %d %q", rep.refused, out.String())
	}
	if ws, err := agentWorkspacesFromEnv(with(good), os.Geteuid()); err != nil || len(ws) != 1 {
		t.Errorf("start: %v %v", ws, err)
	}
	// a list with no lifecycle configured can never be listed: refused
	if _, err := agentWorkspacesFromEnv(func(k string) string {
		if k == envAgentWorkspaces {
			return good
		}
		return ""
	}, os.Geteuid()); err == nil {
		t.Error("accepted without a lifecycle root")
	}
	// unset is silent
	out.Reset()
	rep = &report{out: &out}
	checkAgentWorkspaces(rep, func(string) string { return "" }, os.Geteuid())
	if rep.refused != 0 || out.Len() != 0 {
		t.Errorf("unset must be silent: %q", out.String())
	}
}

// R1238-FIX-1 P3-3: `cirak config check` warns (never refuses) when a listed path does not exist or is not its own real path.
func TestCheckAgentWorkspacesWarnsOnAMissingOrSymlinkedPath(t *testing.T) {
	env, _ := lcEnv(t, "")
	b, err := os.ReadFile(env("CIRAK_LIFECYCLE_CONFIG"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i := strings.Index(s, `"path":"`) + len(`"path":"`)
	lroot := s[i : i+strings.Index(s[i:], `"`)]
	real := filepath.Join(lroot, "real")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(lroot, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	with := func(v string) func(string) string {
		return func(k string) string {
			if k == envAgentWorkspaces {
				return v
			}
			return env(k)
		}
	}
	run := func(v string) (*report, string) {
		var out strings.Builder
		rep := &report{out: &out}
		checkAgentWorkspaces(rep, with(v), os.Geteuid())
		return rep, out.String()
	}
	if rep, out := run(`[{"path":"` + real + `","label":"R"}]`); rep.warnings != 0 || rep.refused != 0 || !strings.Contains(out, "1 agent workspace") {
		t.Errorf("an existing real directory: warnings %d refused %d %q", rep.warnings, rep.refused, out)
	}
	rep, out := run(`[{"path":"` + filepath.Join(lroot, "missing") + `","label":"M"}]`)
	if rep.warnings != 1 || rep.refused != 0 || !strings.Contains(out, "does not exist") || !strings.Contains(out, "entry 1") {
		t.Errorf("a missing directory: warnings %d refused %d %q", rep.warnings, rep.refused, out)
	}
	rep, out = run(`[{"path":"` + link + `","label":"L"}]`)
	if rep.warnings != 1 || rep.refused != 0 || !strings.Contains(out, "is not its own real path") {
		t.Errorf("a symlinked path: warnings %d refused %d %q", rep.warnings, rep.refused, out)
	}
	// the start is not affected: a missing or symlinked path is accepted there (the console just lists nothing for it)
	if _, err := agentWorkspacesFromEnv(with(`[{"path":"`+link+`","label":"L"}]`), os.Geteuid()); err != nil {
		t.Errorf("the start refused a symlinked path: %v", err)
	}
}

// R1238-FIX-1 P3-4 (mutant B5): the whole `cirak config check` runs the agent workspaces row.
func TestConfigCheckRunsTheAgentWorkspacesRow(t *testing.T) {
	env := map[string]string{envAgentWorkspaces: `nope`}
	var out, errb strings.Builder
	getenv := func(k string) string { return env[k] }
	runConfig([]string{"check"}, getenv, []string{envAgentWorkspaces + "=nope"}, os.Geteuid(), &out, &errb)
	if !strings.Contains(out.String(), "REFUSED  console.agent_workspaces must be a JSON array") {
		t.Errorf("`config check` did not run the agent workspaces row:\n%s", out.String())
	}
}
