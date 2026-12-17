package main

import (
	"os"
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
