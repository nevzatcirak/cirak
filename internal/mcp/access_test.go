package mcp

import (
	"context"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/access"
	"github.com/nevzatcirak/cirak/internal/projects"
)

// ADR-044 slice P0: every tool this server registers names a row of the table (or is open), and a tool that does not is refused by call.

func registeredToolNames(t *testing.T) []string {
	t.Helper()
	var names []string
	seen := map[string]bool{}
	re := regexp.MustCompile(`register\[[^\]]*\]\w*\([^,]+,[^,]+,\s*"([a-z_]+)"`)
	loop := regexp.MustCompile(`range \[\]string\{((?:"[a-z_]+",?\s*)+)\}\s*\{\s*\n\s*register\[`)
	lit := regexp.MustCompile(`"([a-z_]+)"`)
	files, _ := os.ReadDir(".")
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".go") || strings.HasSuffix(f.Name(), "_test.go") {
			continue
		}
		b, _ := os.ReadFile(f.Name())
		for _, m := range re.FindAllStringSubmatch(string(b), -1) {
			if !seen[m[1]] {
				seen[m[1]] = true
				names = append(names, m[1])
			}
		}
		for _, m := range loop.FindAllStringSubmatch(string(b), -1) {
			for _, n := range lit.FindAllStringSubmatch(m[1], -1) {
				if !seen[n[1]] {
					seen[n[1]] = true
					names = append(names, n[1])
				}
			}
		}
	}
	return names
}

func TestEveryRegisteredToolAsksTheAccessTable(t *testing.T) {
	names := registeredToolNames(t)
	if len(names) < 20 {
		t.Fatalf("only %d tools were found in the source: %v", len(names), names)
	}
	for _, n := range names {
		if _, ok := access.ToolRow(n); !ok && !access.OpenTools[n] {
			t.Errorf("tool %q is registered and no row of internal/access names it", n)
		}
	}
	for n := range access.ToolRows { // no row for a tool that does not exist
		found := false
		for _, m := range names {
			found = found || m == n
		}
		if !found {
			t.Errorf("internal/access names the tool %q and no tool is registered by that name", n)
		}
	}
}

func TestACallToAToolTheTableDoesNotNameIsRefused(t *testing.T) {
	s := &Server{}
	if _, err := s.call(t.Context(), "no_such_tool", args{}); err == nil || !strings.Contains(err.Error(), "no such tool") {
		t.Errorf("an unnamed tool was not refused: %v", err)
	}
}

func TestASecondPersonCallsNoToolOfAThingAndSeesNoProject(t *testing.T) {
	old := personOf
	defer func() { personOf = old }()
	reg := fakeLister{entries: []projects.Entry{{Name: "api", Remote: "acme/api"}, {Name: "mine", Remote: "acme/mine", Owner: "elif"}}}
	s := &Server{Projects: &ProjectsConfig{Registry: reg, Max: 5}}
	if got := s.listProjects(context.Background()); got.Count != 2 {
		t.Fatalf("the one person (the administrator) sees %d projects, want both of the table", got.Count)
	}
	personOf = func(string) string { return "elif" }
	got := s.listProjects(context.Background())
	if got.Count != 1 || got.Projects[0].Name != "mine" {
		t.Errorf("a person sees %+v, want only their own project (a list is filtered, not refused)", got.Projects)
	}
	for name := range access.ToolRows { // R2509-A P1-1: every tool of the table, list_catalog and get_harness_capabilities included
		if name == "list_projects" {
			continue // filtered, not refused, for a person who owns something
		}
		if _, err := s.call(t.Context(), name, args{}); err == nil || !strings.Contains(err.Error(), "no such tool") {
			t.Errorf("%s: a person who owns nothing was not refused: %v", name, err)
		}
	}
}
