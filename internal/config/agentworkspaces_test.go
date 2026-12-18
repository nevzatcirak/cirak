package config

import (
	"strings"
	"testing"
)

func TestParseAgentWorkspaces(t *testing.T) {
	ok := `[{"path":"/srv/a","label":"A","project":"p","harness":"claudecode"},{"path":"/srv/b","label":"B"}]`
	ws, err := ParseAgentWorkspaces(ok)
	if err != nil || len(ws) != 2 || ws[0].Harness != "claudecode" {
		t.Fatalf("%v %v", ws, err)
	}
	if ws, err := ParseAgentWorkspaces("  "); err != nil || ws != nil {
		t.Errorf("blank is the empty list: %v %v", ws, err)
	}
	bad := map[string]string{
		"relative":  `[{"path":"srv/a","label":"A"}]`,
		"unclean":   `[{"path":"/srv/a/","label":"A"}]`,
		"root":      `[{"path":"/","label":"A"}]`,
		"nolabel":   `[{"path":"/srv/a"}]`,
		"longlabel": `[{"path":"/srv/a","label":"` + strings.Repeat("x", 41) + `"}]`,
		"control":   `[{"path":"/srv/a","label":"a\u0007b"}]`,
		"duplicate": `[{"path":"/srv/a","label":"A"},{"path":"/srv/a","label":"B"}]`,
		"unknown":   `[{"path":"/srv/a","label":"A","x":1}]`,
		"harness":   `[{"path":"/srv/a","label":"A","harness":"vim"}]`,
		"trailing":  `[{"path":"/srv/a","label":"A"}] []`,
		"notarray":  `{"path":"/srv/a"}`,
		"spaceedge": `[{"path":"/srv/a","label":" A"}]`,
		"toomany":   "[" + strings.TrimSuffix(strings.Repeat(`{"path":"/srv/a","label":"A"},`, 17), ",") + "]",
	}
	for name, raw := range bad {
		if _, err := ParseAgentWorkspaces(raw); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestValidateAgentWorkspacesUnder(t *testing.T) {
	ws := []AgentWorkspace{{Path: "/srv/w/c", Label: "C"}}
	if err := ValidateAgentWorkspacesUnder(ws, []string{"/srv/w"}); err != nil {
		t.Error(err)
	}
	if err := ValidateAgentWorkspacesUnder(ws, []string{"/srv/w/c"}); err != nil {
		t.Error("the root itself counts:", err)
	}
	for _, roots := range [][]string{nil, {"/srv/x"}, {"/srv/w/c/d"}, {"/srv/wx"}} {
		if err := ValidateAgentWorkspacesUnder(ws, roots); err == nil {
			t.Errorf("accepted with roots %v", roots)
		}
	}
}

// R1238-FIX-1 P3-1: like checkStrictKeys in internal/lifecycle/config.go, a case-variant key, a duplicate key and null are refused.
func TestParseAgentWorkspacesIsStrictAboutKeys(t *testing.T) {
	bad := map[string]string{
		"case variant key":    `[{"Path":"/srv/a","label":"A"}]`,
		"upper label":         `[{"path":"/srv/a","LABEL":"A"}]`,
		"duplicate key":       `[{"path":"/srv/a","path":"/srv/b","label":"A"}]`,
		"duplicate label":     `[{"path":"/srv/a","label":"A","label":"B"}]`,
		"null list":           `null`,
		"null entry":          `[null]`,
		"null field":          `[{"path":"/srv/a","label":null}]`,
		"null optional":       `[{"path":"/srv/a","label":"A","project":null}]`,
		"non-object entry":    `["/srv/a"]`,
		"number field":        `[{"path":"/srv/a","label":1}]`,
		"nested object value": `[{"path":"/srv/a","label":{"x":1}}]`,
	}
	for name, raw := range bad {
		if _, err := ParseAgentWorkspaces(raw); err == nil {
			t.Errorf("%s accepted: %s", name, raw)
		}
	}
	if ws, err := ParseAgentWorkspaces(`[]`); err != nil || len(ws) != 0 {
		t.Errorf("an empty array is the empty list: %v %v", ws, err)
	}
}
