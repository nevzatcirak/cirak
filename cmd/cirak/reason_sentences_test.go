package main

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/reasontext"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// closedWords are the string constants named Reason* in the Go files of dir (tests left out): the closed words of a refusal.
func closedWords(t *testing.T, dir string) map[string]string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	fset := token.NewFileSet()
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range af.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.CONST {
				continue
			}
			for _, sp := range g.Specs {
				vs := sp.(*ast.ValueSpec)
				for i, n := range vs.Names {
					if !strings.HasPrefix(n.Name, "Reason") || i >= len(vs.Values) {
						continue
					}
					if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
						v, _ := strconv.Unquote(lit.Value)
						out[v] = filepath.Base(f) + ":" + n.Name
					}
				}
			}
		}
	}
	return out
}

// LIVE-1 (task #2120): every closed word a create_session or a send_prompt can answer, of the workspace provider, the project binding and the ensurer, has its plain sentence. A new
// word without one fails here: give it a sentence in internal/reasontext, or name it below with the reason it needs none.
func TestEveryClosedWordOfACreateOrASendHasItsSentence(t *testing.T) {
	// words that are never the answer of a create or a send (W6 delete), or that are told by a sentence of their own elsewhere
	notHere := map[string]string{
		"host_workspace":                  "delete only",
		"workspace_delete_off":            "delete only",
		"workspace_export_off":            "delete only",
		"workspace_export_over_bound":     "delete only",
		"workspace_not_dormant":           "delete only",
		"workspace_export_unverified":     "delete only",
		"workspace_has_stashes":           "delete only",
		"export_failed":                   "delete only (FIX-OLD-REMOVE: a removal's step)",
		"archive_failed":                  "delete only (FIX-OLD-REMOVE: a removal's step)",
		"record_failed":                   "delete only (FIX-OLD-REMOVE: a removal's step)",
		"export_failed_repository":        "delete only (FIX-NO-REPO-REMOVE: the part of a removal's export that failed)",
		"export_failed_files":             "delete only (FIX-NO-REPO-REMOVE: the part of a removal's export that failed)",
		"export_failed_transcripts":       "delete only (FIX-NO-REPO-REMOVE: the part of a removal's export that failed)",
		"export_failed_writing":           "delete only (FIX-NO-REPO-REMOVE: the part of a removal's export that failed)",
		"workspace_sessions_not_archived": "delete only",
		"workspace_runs_full":             "runner.RunsFullSentence (with the limit)",
		"workspace_work_body":             "runner.WorkBodySentence",
		"workspace_work_old":              "runner.WorkOldSentence",
		"workspace_agent_layout":          "mcp agentLayoutSentence",
		"workspace_main_first":            "mcp mainFirstSentence (with the names)",
		"workspace_names_full":            "mcp workspacesFullSentence (with the limit and the names)",
		"workspace_disk_down":             "mcp setResourcesRefusal (set_workspace_resources only)",
		"workspace_not_found":             "mcp setResourcesRefusal (set_workspace_resources only)",
		"workspace_choice_kept":           "mcp setResourcesRefusal (set_workspace_resources only, with the provider's word; FIX-2865)",
		"workspace_over_ceiling":          "mcp overCeilingSentence (with the field, the value and the ceiling; RESOURCES-BY-JOB)",
	}
	words := closedWords(t, filepath.Join("..", "..", "internal", "workspace"))
	for w, n := range closedWords(t, filepath.Join("..", "..", "internal", "wsbind")) {
		words[w] = n
	}
	for w, n := range closedWords(t, ".") {
		words[w] = n
	}
	// FIX-2142 (P2-1 of #2156): the lifecycle manager's words (a send to a dormant or unseeded workspace) and the MCP tools' own words are read too
	for _, dir := range []string{filepath.Join("..", "..", "internal", "workspace", "wslife"), filepath.Join("..", "..", "internal", "mcp")} {
		for w, n := range closedWords(t, dir) {
			words[w] = n
		}
	}
	if words["workspace_dormant"] == "" || words["workspace_not_seeded"] == "" || words["workspace_main_first"] == "" {
		t.Fatal("the lifecycle manager's and the MCP tools' words were not read")
	}
	if len(words) < 60 || words["workspace_host_full"] == "" || words["root_replaced"] == "" || words["seeder_not_wired"] == "" {
		t.Fatalf("the words were not all read: %d", len(words))
	}
	for w, n := range words {
		if why, ok := notHere[w]; ok {
			if reasontext.Has(w) && why == "delete only" {
				t.Errorf("%s (%s) is listed as without a sentence but has one", w, n)
			}
			continue
		}
		if !reasontext.Has(w) {
			t.Errorf("%s (%s) has no plain sentence: a create_session or a send_prompt would tell only the word", w, n)
		}
		if got := runner.StartRefusalText(w); w != "workspace_runs_full" && !strings.HasPrefix(got, w+": ") {
			t.Errorf("send_prompt tells %s as %q", w, got)
		}
	}
	// FIX-2142 (P3-1 of #2156): no sentence is kept for a word nothing answers any more
	for _, w := range reasontext.Words() {
		if words[w] == "" {
			t.Errorf("reasontext has a sentence for %s, which no scanned Reason* constant is", w)
		}
	}
	for _, w := range []string{"workspace_work_body", "workspace_work_old"} {
		if got := runner.StartRefusalText(w); !strings.HasPrefix(got, w+": ") || len(got) < 60 {
			t.Errorf("%s: %q", w, got)
		}
	}
}

// The ensurer gives create_session the numbers of the provider's refusal, under any wrapping (withReasonWords).
func TestTheEnsurerPassesTheRefusalsNumbersToCreateSession(t *testing.T) {
	d := &reasontext.Detail{Used: 1, Own: 2, Bound: 2, Names: []string{"cirak/main"}}
	err := createWorkspaces{}.refusal(withReasonWords(&workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonHostFull, Detail: d}))
	var we *mcp.WorkspaceError
	if !errors.As(err, &we) || we.Reason != workspace.ReasonHostFull || we.Detail != d {
		t.Errorf("%#v", err)
	}
	// and a send to a stopped workspace (START-23) gives the runner the same numbers
	var sd runner.StartRefusalDetail
	if r := routedRefusal(&workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonHostFull, Detail: d}); !errors.As(r, &sd) || sd.StartRefusedDetail() != d {
		t.Errorf("the routed refusal: %#v", r)
	}
}

// FIX-2142 (P2-2 of #2156): the lifecycle manager's start cap reaches send_prompt as the start cap, with its number, through the router's wrapping.
func TestTheStartCapIsToldAsItselfThroughTheRouter(t *testing.T) {
	we := &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonQuota, Detail: &reasontext.Detail{Quota: reasontext.QuotaStarts, Max: 7}}
	var sd runner.StartRefusalDetail
	if !errors.As(routedRefusal(fmt.Errorf("start: %w", we)), &sd) {
		t.Fatal("the router's refusal carries no detail")
	}
	got := runner.StartRefusalTextDetail(workspace.ReasonQuota, 0, sd.StartRefusedDetail())
	if !strings.HasPrefix(got, "workspace_quota: too many workspaces were started in the last hour: 7 workspaces") || !strings.Contains(got, "workspace_start_per_hour") || strings.Contains(got, "max_workspaces") {
		t.Fatalf("%q", got)
	}
}
