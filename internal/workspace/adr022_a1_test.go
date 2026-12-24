package workspace

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// ADR-022 A1 (task #1796, D114): a docs-only PROPOSED amendment on workspaces for cloned projects. The record is text, so this test pins its shape and its honesty: the sections in
// order, the decisions the task names, at most three DESIGN-QUESTIONs each with a recommendation, the slices with a "does not ship" column, UNVERIFIED labels, that every identifier it
// cites exists, and the pointer from A6.

const a22Rel = "docs/adr/ADR-022-A1-workspaces-for-cloned-projects.md"

func a22Text(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../" + a22Rel)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func a22Need(t *testing.T, where, s string, words ...string) {
	t.Helper()
	for _, w := range words {
		if !strings.Contains(s, w) {
			t.Errorf("%s lacks %q", where, w)
		}
	}
}

func TestADR022A1HasItsSectionsInOrderAndIsProposed(t *testing.T) {
	s := a22Text(t)
	if !strings.HasPrefix(s, "# ADR-022 Amendment A1: workspaces for cloned projects (D114)") {
		t.Error("the title is not the amendment's")
	}
	head := s[:strings.Index(s, "## 0.")]
	a22Need(t, "the status", head, "**PROPOSED**", "task #1796", "**D114**", "UNVERIFIED", "two security reviews")
	last := -1
	for _, h := range []string{"## 0. Summary", "## 1. What exists", "## 2. The binding", "## 3. What a hostile input", "## 4. Which template", "## 5. The content", "## 6. Chat",
		"## 7. Threat rows", "## 8. Slices", "## 9. What changes in ADR-038 A6", "## 10. DESIGN-QUESTIONs", "## 11. Facts and their sources"} {
		i := strings.Index(s, "\n"+h)
		if i < 0 {
			t.Fatalf("no section %q", h)
		}
		if i < last {
			t.Errorf("section %q is out of order", h)
		}
		last = i
	}
}

func TestADR022A1StatesTheDecisionsTheTaskNames(t *testing.T) {
	s := a22Text(t)
	a22Need(t, "the record", s,
		// part 1: the binding
		"the workspace record itself", "never opens a host directory", "**never** `Authorizer.Authorize`", "`create` and `archive` and **never `delete` or `onboard`**", "exactly as long as its workspace record",
		"`root_replaced`", "`ValidName`", "inert", "never changed", "`workspace.default_template`", "unset by default", "`untrusted`", "ReasonProfileUntrusted", "trust statement",
		// part 2: the content
		"git clone --no-hardlinks", "GrantTree", "shares the inode", "https URL built from the registry's `remote`", "never again", "before the first start", "`objects/info/alternates`",
		"`seed_too_large`", "submodule", "LFS", "origin", "One clone per workspace, at `/work` itself", "(b)", "not recommended now", "`core.fsmonitor`", "hooks",
		// part 3: Chat
		"`project`", "`created`", "`branch`", "`can_push`", "**No new free field.**", "`workspace_not_bound`")
}

func TestADR022A1DesignQuestionsAreAtMostThreeAndEachHasARecommendation(t *testing.T) {
	s := a22Text(t)
	i := strings.Index(s, "\n## 10. DESIGN-QUESTIONs")
	if i < 0 {
		t.Fatal("no section 10")
	}
	rest := s[i:]
	if j := strings.Index(rest[3:], "\n## "); j >= 0 {
		rest = rest[:j+3]
	}
	n := len(regexp.MustCompile(`(?m)^\d+\. \*\*WP-DQ-\d`).FindAllString(rest, -1))
	if n == 0 || n > 3 {
		t.Fatalf("%d DESIGN-QUESTIONs", n)
	}
	if got := strings.Count(rest, "**Recommendation"); got < n {
		t.Errorf("%d questions and %d recommendations", n, got)
	}
}

func TestADR022A1SlicesSayWhatTheyDoNotShipAndNothingUnverifiedIsPresentedAsRun(t *testing.T) {
	s := a22Text(t)
	i := strings.Index(s, "\n## 8. Slices")
	sl := s[i:]
	sl = sl[:strings.Index(sl[3:], "\n## ")+3]
	a22Need(t, "the slices", sl, "Does not ship", "**WP1**", "**WP2**", "**WP3**", "two security reviews")
	a22Need(t, "the limits", s, "**UNVERIFIED, all of them:**", "Nothing was run against Docker")
}

func TestADR022A1CitedIdentifiersExistAndTheSeedIsNotBuilt(t *testing.T) {
	s := a22Text(t)
	read := func(p string) string {
		b, err := os.ReadFile("../../" + p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for file, ids := range map[string][]string{
		"cmd/cirak/workspaceensure.go":             {"func workspaceIDFor", "func (e *workspaceEnsurer) WorkDir", "func makeSubdir"},
		"internal/mcp/create.go":                   {"root is not a configured lifecycle root", "OpenCode does not run in a workspace yet"},
		"internal/projects/clone.go":               {"func CloneArgv", "func CloneEnv", "func (c *Cloner) Dest", "protocol.allow=never", "--template="},
		"internal/projects/projects.go":            {"func ValidName", "DefaultCloneMaxBytes", "DefaultMaxProjects"},
		"internal/projects/registry.go":            {"StateSessionReady", "StatePaused", "StateCloned"},
		"internal/projects/credential.go":          {"func CheckCloneRoot"},
		"internal/workspace/registry.go":           {"ProfileFiles"},
		"internal/workspace/workspace.go":          {"ReasonSpecConflict", "ReasonProfileUntrusted", "ReasonQuota"},
		"internal/workspace/docker/grant_linux.go": {"func GrantTree"},
		"internal/lifecycle/authz.go":              {"causeRootReplaced", "root_replaced"},
		"internal/lifecycle/config.go":             {"DefaultMaxSessions", "DefaultCreatePerHour", "DefaultMaxTotalSession", "ModeOnboard", "ModeDelete"},
	} {
		src := read(file)
		for _, id := range ids {
			if !strings.Contains(src, id) {
				t.Errorf("%s no longer has %q, which the record cites", file, id)
			}
		}
	}
	// the record is a proposal: none of what it proposes exists yet. When a slice is built this list shrinks and the record gains an "As built" section.
	for file, words := range map[string][]string{
		"internal/workspace/registry.go": {"RootDev", "Seeded"},
		"cmd/cirak/workspaceensure.go":   {"seed_too_large", "no-hardlinks"},
		"internal/config/schema.go":      {"default_template"},
	} {
		src := read(file)
		for _, w := range words {
			if strings.Contains(src, w) {
				t.Errorf("%s has %q: the record says it is not built", file, w)
			}
		}
	}
	if !strings.Contains(read("internal/workspace/docker/grant_linux.go"), "func GrantTree") {
		t.Error("GrantTree is gone")
	}
	a22Need(t, "the record", s, "has no caller")
}

func TestADR022A1IsPointedToFromA6(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-038-A6-workspace-pages-in-the-console.md")
	if err != nil {
		t.Fatal(err)
	}
	a22Need(t, "A6", string(b), "ADR-022-A1-workspaces-for-cloned-projects.md", "task #1796", "templated-root step")
}
