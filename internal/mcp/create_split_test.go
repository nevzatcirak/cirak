package mcp

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nevzatcirak/cirak/internal/mcpclient"
	"github.com/nevzatcirak/cirak/internal/security"
)

// SPLIT-1 (task #2047, ADR-022 A2 3.2, D136): create_session{project, workspace, agent}. The name goes to the workspace source, the answer names the workspace, the key's fingerprint
// holds the name, and a project at its number of workspaces is refused with the number and where it is set.

type namedWS struct {
	*agentWS
	named []string // root|workspace|agent|subdir of each call
	err   error
}

func (n *namedWS) ProjectNamedWorkDir(ctx context.Context, root, name, agent, subdir string) (string, string, WorkspaceView, error) {
	n.named = append(n.named, root+"|"+name+"|"+agent+"|"+subdir)
	if n.err != nil {
		return "", "", WorkspaceView{}, n.err
	}
	d, id, v, err := n.agentWS.ProjectAgentWorkDir(ctx, root, agent, subdir)
	v.Name = name
	return d, id, v, err
}

func TestAWorkspaceNameIsPassedToTheSourceAndTheAnswerNamesIt(t *testing.T) {
	e, _, pw, _ := projEnv(t, "")
	nw := &namedWS{agentWS: &agentWS{projWS: pw}}
	e.cc.SetWorkspaces(nw)
	out, err := e.create(args{Project: "api", Workspace: "b", Agent: "docs", IdempotencyKey: "key-split-0001"})
	if err != nil {
		t.Fatal(err)
	}
	if len(nw.named) != 1 || nw.named[0] != boundRoot+"|b|docs|" || len(nw.got) != 1 {
		t.Fatalf("the source was asked %v", nw.named)
	}
	if out.Workspace == nil || out.Workspace.Name != "b" || out.Workspace.Agent != "docs" {
		t.Fatalf("the workspace object: %+v", out.Workspace)
	}
	// no name is main (empty to the source, `main` in the answer); the same key with another name is another request
	out, err = e.create(args{Project: "api", IdempotencyKey: "key-split-0002"})
	if err != nil || nw.named[1] != boundRoot+"|||" || out.Workspace.Name != "main" {
		t.Fatalf("no name: %v %v %+v", err, nw.named, out.Workspace)
	}
	if _, err := e.create(args{Project: "api", Workspace: "c", Agent: "docs", IdempotencyKey: "key-split-0001"}); codeOf(err) != "IDEMPOTENCY_CONFLICT" {
		t.Errorf("the same key with another workspace: %v", err)
	}
}

func TestAWorkspaceNameThatIsNotANameOrComesWithoutAProjectIsRefusedBeforeAnything(t *testing.T) {
	e, f, pw, _ := projEnv(t, "")
	nw := &namedWS{agentWS: &agentWS{projWS: pw}}
	e.cc.SetWorkspaces(nw)
	for _, bad := range []string{"B", "a b", "../x", "a/b", "1a", "-a", strings.Repeat("a", 17)} {
		if _, err := e.create(args{Project: "api", Workspace: bad, IdempotencyKey: "key-split-bad1"}); codeOf(err) != "INVALID_INPUT" {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if _, err := e.create(args{Root: e.rootA, Workspace: "b", IdempotencyKey: "key-split-bad2"}); codeOf(err) != "INVALID_INPUT" {
		t.Errorf("a workspace with a root: %v", err)
	}
	if len(nw.named) != 0 || f.n() != 0 {
		t.Errorf("a refused name reached the source (%v) or the bootstrap (%d)", nw.named, f.n())
	}
	// a source that serves only main refuses another name rather than opening main
	e2, f2, pw2, _ := projEnv(t, "")
	e2.cc.SetWorkspaces(&agentWS{projWS: pw2})
	if _, err := e2.create(args{Project: "api", Workspace: "b", IdempotencyKey: "key-split-bad3"}); codeOf(err) != "FORBIDDEN" || f2.n() != 0 {
		t.Errorf("a name on a source without names: %v (%d bootstraps)", err, f2.n())
	}
	if _, err := e2.create(args{Project: "api", Workspace: "main", IdempotencyKey: "key-split-main"}); err != nil {
		t.Errorf("main on a source without names: %v", err)
	}
}

// D136: at the project's number the answer names the number and where it is set (the console only), in closed words; the number is a count, never a source's text.
func TestAProjectAtItsNumberOfWorkspacesIsToldTheNumberAndWhereItIsSet(t *testing.T) {
	e, f, pw, _ := projEnv(t, "")
	nw := &namedWS{agentWS: &agentWS{projWS: pw}, err: &WorkspaceError{Reason: ReasonWorkspacesFull, Limit: 3}}
	e.cc.SetWorkspaces(nw)
	_, err := e.create(args{Project: "api", Workspace: "d", IdempotencyKey: "key-split-full"})
	if codeOf(err) != "FORBIDDEN" || f.n() != 0 {
		t.Fatalf("got %v (%d bootstraps)", err, f.n())
	}
	for _, w := range []string{"workspace_names_full", "3 workspaces", "Cirak console", "project's page"} {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("the refusal %q does not say %q", err, w)
		}
	}
	if got := workspaceRefusal(&WorkspaceError{Reason: ReasonWorkspacesFull, Limit: 1}).Error(); !strings.Contains(got, "1 workspace,") {
		t.Errorf("one: %q", got)
	}
	for _, n := range []int{0, 17, -1} { // a number out of the bound is the plain closed word, never a sentence with it
		if got := workspaceRefusal(&WorkspaceError{Reason: ReasonWorkspacesFull, Limit: n}).Error(); strings.Contains(got, "console") {
			t.Errorf("limit %d: %q", n, got)
		}
	}
}

func TestTheAnswersWorkspaceNameIsANameOrMain(t *testing.T) {
	for in, want := range map[string]string{"": "main", "b": "b", "../x": "main", "B": "main", strings.Repeat("a", 17): "main"} {
		if got := workspaceInfoOf("ws_x", WorkspaceView{State: "running", Name: in}).Name; got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// The name travels the whole way: the tool's input, the conversion to args, the workspace source (a mutant that drops it in the conversion is killed here).
func TestAWorkspaceNameOverTheMCPTransportReachesTheSource(t *testing.T) {
	e, _, pw, _ := projEnv(t, "")
	nw := &namedWS{agentWS: &agentWS{projWS: pw}}
	e.cc.SetWorkspaces(nw)
	pol, err := security.New([]string{e.rootA}, []string{"ses_none"})
	if err != nil {
		t.Fatal(err)
	}
	e.s.Policy = pol
	e.s.Token = strings.Repeat("t", 32)
	ts := httptest.NewServer(e.s)
	t.Cleanup(ts.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	client, err := mcpclient.Connect(ctx, ts.URL, e.s.Token)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	out := decode[CreateOutput](t, invoke(t, client, "create_session", map[string]any{"project": "api", "workspace": "b", "idempotency_key": "key-mcp-split01"}, false))
	if len(nw.named) != 1 || nw.named[0] != boundRoot+"|b||" || out.Workspace == nil || out.Workspace.Name != "b" {
		t.Fatalf("source %v, answer %+v", nw.named, out.Workspace)
	}
	cctx, ccancel := context.WithTimeout(ctx, 3*time.Second)
	defer ccancel()
	r, err := client.CallTool(cctx, &sdk.CallToolParams{Name: "create_session", Arguments: map[string]any{"project": "api", "workspace": "../x", "idempotency_key": "key-mcp-split02"}})
	if err == nil && (r == nil || !r.IsError) {
		t.Error("a path as a workspace was accepted")
	}
}

// FIX-2054: a further name before main is refused with what to do and the names that exist; the names at the number are told too, and only names are ever told.
func TestTheRefusalsOfANameSayWhichWorkspacesExist(t *testing.T) {
	got := workspaceRefusal(&WorkspaceError{Reason: ReasonMainFirst}).Error()
	for _, w := range []string{"workspace_main_first", "workspace main", "it has: none"} {
		if !strings.Contains(got, w) {
			t.Errorf("main first, none: %q does not say %q", got, w)
		}
	}
	got = workspaceRefusal(&WorkspaceError{Reason: ReasonMainFirst, Names: []string{"b", "../etc", "C", "zeta"}}).Error()
	if !strings.Contains(got, "it has: b, zeta)") || strings.Contains(got, "etc") || strings.Contains(got, "C,") {
		t.Errorf("main first with names: %q", got)
	}
	got = workspaceRefusal(&WorkspaceError{Reason: ReasonWorkspacesFull, Limit: 2, Names: []string{"b", "main"}}).Error()
	if !strings.Contains(got, "2 workspaces") || !strings.Contains(got, "it has: b, main)") {
		t.Errorf("full with names: %q", got)
	}
	e, f, pw, _ := projEnv(t, "")
	nw := &namedWS{agentWS: &agentWS{projWS: pw}, err: &WorkspaceError{Reason: ReasonMainFirst, Names: []string{"b"}}}
	e.cc.SetWorkspaces(nw)
	if _, err := e.create(args{Project: "api", Workspace: "c", IdempotencyKey: "key-split-mf01"}); codeOf(err) != "FORBIDDEN" || !strings.Contains(err.Error(), "workspace_main_first") || f.n() != 0 {
		t.Errorf("the create: %v (%d bootstraps)", err, f.n())
	}
}

// WALK-23 (task #2087): another agent in a layout 1 workspace was refused with "workspace_agent_layout: the workspace could not be made or started": no why, no way on.
func TestAnotherAgentInAWorkspaceMadeBeforeIsRefusedInPlainWords(t *testing.T) {
	got := workspaceRefusal(&WorkspaceError{Reason: ReasonAgentLayout}).Error()
	for _, w := range []string{"workspace_agent_layout", "made before", "the one agent main", "without an agent name", "second workspace", "console"} {
		if !strings.Contains(got, w) {
			t.Errorf("the refusal lacks %q: %s", w, got)
		}
	}
	if strings.Contains(got, "could not be made or started") {
		t.Errorf("the refusal is the generic sentence: %s", got)
	}
	if other := workspaceRefusal(&WorkspaceError{Reason: "a_word_with_no_sentence"}).Error(); !strings.Contains(other, "could not be made or started") { // LIVE-1: every known word has its own sentence now
		t.Errorf("another closed reason is no longer told as it was: %s", other)
	}
}
