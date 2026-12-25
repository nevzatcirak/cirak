package workspace

import (
	"io/fs"
	"os"
	"path/filepath"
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
		"## 7. Threat rows", "## 8. Slices", "## 9. What changes in ADR-038 A6", "## 10. DESIGN-QUESTIONs", "## 11. Facts and their sources", "## 12. As built: WP1"} {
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
		"the workspace record itself", "never becomes a session directory", "never a session directory", "**never** `Authorizer.Authorize`", "**will** grant `create` (WP1) and `archive` (WP4, below) and **never `delete` or `onboard`**", "exactly as long as its workspace record",
		"`root_replaced`", "`ValidName`", "inert", "never changed", "`workspace.default_template`", "unset by default", "`untrusted`", "ReasonProfileUntrusted", "trust statement",
		// part 2: the content
		"git clone --no-hardlinks", "GrantTree", "shares the inode", "https URL built from the registry's `remote`", "never again", "before the first start", "`objects/info/alternates`",
		"`seed_too_large`", "submodule", "LFS", "origin", "One clone per workspace, at `/work` itself", "(b)", "not recommended now", "`core.fsmonitor`", "hooks",
		// part 3: Chat
		"`project`", "`created`", "`branch`", "`can_push`", "**No new free field.**", "`workspace_not_bound`",
		// the review round (#1799, #1800, task #1803)
		"cannot be archived today", "`causeNoRoot`", "`WorkspaceSessions.RootOf(sess.Root)`", "**do not call `Authorize` on the workspace path**", "no new D-item and no new DESIGN-QUESTION", "**WP4**",
		"an injected conversation onboards an attacker's repository and binds it", "`onboard_repository`", "`projects.remote_allow`", "never a wide list", "**This is why the recommended default is `untrusted`**",
		"a tracked symlink or FIFO", "`ProjectRemote`", "per-project lock", "`git --version`", "**2.45.1**", "`git_too_old`", "No `transfer.fsckObjects` here", "`--no-local`",
		"`Nlink > 1`", "one mapped uid for every workspace", "D115", "`filter=evil`", "**will** run git by absolute path", "`--no-pager --no-ext-diff --no-textconv`", "`GIT_CONFIG_GLOBAL=/dev/null`",
		"`^[A-Za-z0-9._/-]{1,100}$`", "`cirak config check` **warns**", "(D114 decided that Chat may bind; this is not reopened.)",
		// D117 (task #1810)
		"**D117**", "**not the maintainer's answers**", "**Decided by D117: the key option**", "**Decided by D117: (a)**", "**Decided by D117: accepted for WP2**", "**WP5**", "has **no login** in it", "**unset in the product**")
	if strings.Contains(s, "(a) **No**: only the console binds") {
		t.Error("WP-DQ-1 offers the option D114 closed")
	}
	// the recipe is pinned as a command, not as a phrase: the exact line of section 5 carries the token that makes the copy a copy
	i := strings.Index(s, "\n## 5. The content")
	j := strings.Index(s, "\n## 6. Chat")
	if i < 0 || j < i {
		t.Fatal("section 5 or 6 not found")
	}
	var recipe string
	for _, l := range strings.Split(s[i:j], "\n") {
		if strings.HasPrefix(l, "`git -c protocol.allow=never") {
			recipe = l
		}
	}
	for _, w := range []string{" clone --no-hardlinks --template= --no-tags --single-branch -- ", "-c protocol.file.allow=always", "-c core.hooksPath=/dev/null", "-c core.fsmonitor=false"} {
		if !strings.Contains(recipe, w) {
			t.Errorf("the recipe command lacks %q: %s", w, recipe)
		}
	}
	if strings.Contains(recipe, "transfer.fsckObjects") {
		t.Error("the recipe claims fsck for a local copy")
	}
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
		"internal/workspace/docker/grant_linux.go": {"func GrantTree(", "O_NOFOLLOW", "SameFile"},
		"internal/mcp/archive_claude.go":           {"c.auth.Authorize(ctx, sess.Root, lifecycle.ModeArchive)"},
		"internal/mcp/archive.go":                  {"c.auth.Authorize(ctx, v.Directory, lifecycle.ModeArchive)"},
		"internal/mcp/create_claude.go":            {"c.auth.CheckRoot(ctx, root.Path)", "c.ws.RootOf"},
		"internal/lifecycle/authz.go":              {"causeRootReplaced", "root_replaced", "causeNoRoot", "func (a *Authorizer) CheckRoot"},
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
		"internal/workspace/registry.go": {"RootDev", "Seeded", "ProjectRemote", "Branch"},
		"cmd/cirak/workspaceensure.go":   {"seed_too_large", "no-hardlinks"},
	} {
		src := read(file)
		for _, w := range words {
			if strings.Contains(src, w) {
				t.Errorf("%s has %q: the record says it is not built", file, w)
			}
		}
	}
	// WP1 (task #1810) is built: what section 12 says is there, in the file it names
	for file, words := range map[string][]string{
		"internal/workspace/registry.go":        {"type Binding struct", "Binding Binding"},
		"internal/wsbind/wsbind.go":             {"ReasonRootChanged", "func (b *Binder) Admit", "func (b *Binder) Resolve"},
		"internal/mcp/create.go":                {"c.bind.Bound(ctx, a.Root)", "type Bindings interface"},
		"internal/mcp/create_claude.go":         {"if !root.Bound {"},
		"cmd/cirak/workspaceensure.go":          {"ReasonNotBound", "e.bindAudit(ctx"},
		"cmd/cirak/workspacebind.go":            {"boundWorkspaceCheck", "workspace_bind"},
		"internal/security/policy.go":           {"func (p *Policy) AllowsBoundWorkspace"},
		"internal/lifecycle/config.go":          {"BoundRootMaxDepth"},
		"internal/overlay/workspaces.go":        {"validBindingState", "project_remote"},
		"internal/workspace/docker/provider.go": {"r.Binding != spec.Binding"},
	} {
		src := read(file)
		for _, w := range words {
			if !strings.Contains(src, w) {
				t.Errorf("%s has no %q, which section 12 says WP1 built", file, w)
			}
		}
	}
	sec12 := s[strings.Index(s, "## 12. As built"):]
	for _, w := range []string{"## 12. As built: WP1 (task #1810)", "`Policy.AllowsBoundWorkspace`", "never reaches `Authorizer.Authorize` or `CheckRoot`", "`workspace_bind`", "`workspace_not_bound`",
		"`root_replaced`", "**Not built (and where it goes).**", "**Not verified here.**", "byte-identical to every earlier file", "`lifecycle.BoundRootMaxDepth` = 2", "`Seeded`, `Branch` and anything else of WP2 are **not** in the record"} {
		if !strings.Contains(sec12, w) {
			t.Errorf("section 12 lost %q", w)
		}
	}
	if !strings.Contains(read("internal/workspace/docker/grant_linux.go"), "func GrantTree") {
		t.Error("GrantTree is gone")
	}
	a22Need(t, "the record", s, "has no caller")
	// "GrantTree has no caller" is the record's reading of `main` when it was written; WP2 added ONE caller, the seed, and this pins that it is the only one (JOIN-SEED, section 14).
	err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || strings.HasPrefix(filepath.Base(path), "grant") || strings.HasSuffix(filepath.ToSlash(path), "internal/workspace/seed/seed.go") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, l := range strings.Split(string(b), "\n") {
			if tl := strings.TrimSpace(l); !strings.HasPrefix(tl, "//") && strings.Contains(tl, "GrantTree(") {
				t.Errorf("%s calls GrantTree: only the seed does (update the record with the slice that adds another)", path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestADR022A1IsPointedToFromA6(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-038-A6-workspace-pages-in-the-console.md")
	if err != nil {
		t.Fatal(err)
	}
	a22Need(t, "A6", string(b), "ADR-022-A1-workspaces-for-cloned-projects.md", "task #1796", "templated-root step")
}

func TestADR022A1Section12FailsClosedUntilASeederExists(t *testing.T) {
	s := a22Text(t)
	i := strings.Index(s, "## 12. As built: WP1")
	sec := s[i:]
	a22Need(t, "section 12", sec, "**Fail closed until a seeder exists", "`seeder_not_wired`", "`workspaceEnsurer.seederReady`", "**in this build no project can be bound**", "do **not** rely on setting it before WP2 is joined",
		"`workspaceSeeder.source`", "**WP2 (#1821, Worker E) wires it**", "**the tombstone case:**", "`docker/delete.go:131`", "`spec_conflict`", "**DESIGN-QUESTION (task #1837, not decided here): re-bind a tombstone, or ship WP1 and WP2 together?**",
		"**keeps its slot**", "written **before** `Create`", "**given by the wiring**", "`(dev, ino)`", "**once per call**")
}

func TestADR022A1Section14RecordsTheJoin(t *testing.T) {
	s := a22Text(t)
	i := strings.Index(s, "\n## 14. As built: JOIN-SEED (task #1863, D120)")
	if i < 0 {
		t.Fatal("no section 14")
	}
	a22Need(t, "section 14", s[i:], "`workspaceSeeder.source` is gone", "`wsbind.Candidate`", "**Readiness is derived, there is no setter**", "seederWired()", "`useSeeder` and the `seederReady` flag are removed",
		"**closed by default (D120; closes P2-X of #1847)**", "`Binder.BoundIDs`", "**no marker** is refused", "**and in `Wake`**", "**What WP3 (#1839) still has to do**", "`TestRehearsalAProjectIsBoundSeededCreatedPromptedAndSurvivesARestart`", "**No new branch is made**", "**UNVERIFIED:**")
}
