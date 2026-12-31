package main

import (
	"context"
	"errors"
	"testing"

	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// AGENT-DIFF (task #2752): the adapter resolves the workspace and the agent's folder from the Bridge's own records and turns the provider's closed words into the tool's.

type diffProv struct {
	lines   docker.LinesOut
	list    docker.DiffList
	gotID   workspace.ID
	gotDir  string
	gotPath string
	calls   int
}

func (p *diffProv) AgentLines(_ context.Context, id workspace.ID, dir, path string) docker.LinesOut {
	p.calls++
	p.gotID, p.gotDir, p.gotPath = id, dir, path
	return p.lines
}
func (p *diffProv) AgentDiffList(_ context.Context, id workspace.ID, dir string) docker.DiffList {
	p.calls++
	p.gotID, p.gotDir = id, dir
	return p.list
}

type diffBinder struct {
	recs []workspace.Record
	err  error
}

func (b diffBinder) RootOf(name string) (string, error) {
	if name == "nope" {
		return "", errors.New("no such project")
	}
	return "/root/" + name, nil
}
func (b diffBinder) LookupAll(context.Context, string) ([]workspace.Record, error) {
	return b.recs, b.err
}

func diffRec(id workspace.ID, project, ws string, st workspace.Status) workspace.Record {
	r := workspace.Record{ID: id, Status: st}
	r.Binding.Project, r.Binding.Workspace = project, ws
	return r
}

func newDiffAdapter(p *diffProv, recs ...workspace.Record) *agentDiffAdapter {
	return &agentDiffAdapter{prov: p, binder: diffBinder{recs: recs}, agents: func(rec workspace.Record) []mcp.CatalogAgent {
		return []mcp.CatalogAgent{{Name: "a1", Directory: "/work/a1"}, {Name: "main", Directory: "/work"}}
	}}
}

func TestTheDiffAdapterResolvesTheWorkspaceAndTheAgentsFolderFromTheRecordsAndNeverFromChat(t *testing.T) {
	const idA, idB = workspace.ID("ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"), workspace.ID("ws_bbbbbbbbbbbbbbbbbbbbbbbbbb")
	p := &diffProv{list: docker.DiffList{Base: "b", Files: []docker.DiffFile{{Path: "a.txt", Added: 2, Removed: 1, LinesKnown: true, Committed: true}, {Path: "n.txt", New: true}, {Path: "u.txt", CommittedUnknown: true}}, Left: 1, Cut: true, Unknown: 1}}
	a := newDiffAdapter(p, diffRec(idB, "other", "", workspace.StatusRunning), diffRec(idA, "shyntr", "", workspace.StatusRunning))
	got, err := a.AgentDiff(context.Background(), mcp.AgentDiffQuery{Project: "shyntr", Workspace: "main", Agent: "a1"})
	if err != nil || got.Word != "" || p.gotID != idA || p.gotDir != "/work/a1" {
		t.Fatalf("%+v %v id %s dir %s", got, err, p.gotID, p.gotDir)
	}
	if got.Base != "b" || len(got.Files) != 3 || !got.Files[2].CommittedUnknown || got.Files[2].Committed || got.Files[0] != (mcp.AgentDiffFileInfo{Path: "a.txt", Added: 2, Removed: 1, LinesKnown: true, Committed: true}) || !got.Files[1].New || got.Left != 1 || !got.FilesCut || got.Unknown != 1 {
		t.Errorf("%+v", got)
	}
	// a named workspace
	a = newDiffAdapter(p, diffRec(idA, "shyntr", "", workspace.StatusRunning), diffRec(idB, "shyntr", "feat", workspace.StatusRunning))
	if _, err := a.AgentDiff(context.Background(), mcp.AgentDiffQuery{Project: "shyntr", Workspace: "feat", Agent: "main"}); err != nil || p.gotID != idB || p.gotDir != "/work" {
		t.Errorf("feat: id %s dir %s %v", p.gotID, p.gotDir, err)
	}
}

func TestTheDiffAdapterAnswersNotFoundWithoutReadingAnythingForAnUnknownThing(t *testing.T) {
	const id = workspace.ID("ws_aaaaaaaaaaaaaaaaaaaaaaaaaa")
	p := &diffProv{}
	a := newDiffAdapter(p, diffRec(id, "shyntr", "", workspace.StatusRunning), diffRec("ws_cccccccccccccccccccccccccc", "shyntr", "gone", workspace.StatusDeleted))
	for _, q := range []mcp.AgentDiffQuery{
		{Project: "nope", Workspace: "main", Agent: "a1"},    // no such project
		{Project: "shyntr", Workspace: "feat", Agent: "a1"},  // no such workspace
		{Project: "shyntr", Workspace: "gone", Agent: "a1"},  // a removed workspace
		{Project: "shyntr", Workspace: "main", Agent: "zzz"}, // no such agent
		{Project: "other", Workspace: "main", Agent: "a1"},   // another project's name over a root that holds none of it
	} {
		got, err := a.AgentDiff(context.Background(), q)
		if err != nil || got.Word != mcp.DiffNotFound {
			t.Errorf("%+v: %+v %v", q, got, err)
		}
	}
	if p.calls != 0 {
		t.Errorf("the provider was read %d times", p.calls)
	}
	b := newDiffAdapter(p)
	b.binder = diffBinder{err: errors.New("records")}
	if got, _ := b.AgentDiff(context.Background(), mcp.AgentDiffQuery{Project: "shyntr", Workspace: "main", Agent: "a1"}); got.Word != mcp.DiffNotFound || p.calls != 0 {
		t.Errorf("unreadable records: %+v", got)
	}
}

func TestTheDiffAdapterTurnsEveryWordOfTheProviderIntoTheToolsAndReadsAFilesPatch(t *testing.T) {
	const id = workspace.ID("ws_aaaaaaaaaaaaaaaaaaaaaaaaaa")
	p := &diffProv{}
	a := newDiffAdapter(p, diffRec(id, "shyntr", "", workspace.StatusRunning))
	want := map[string]string{
		docker.LinesStopped: mcp.DiffStopped, docker.LinesNoBase: mcp.DiffNoBase, docker.LinesNoGit: mcp.DiffNoGit,
		docker.LinesNoChange: mcp.DiffNoChange, docker.LinesBinary: mcp.DiffBinary, docker.LinesFailed: mcp.DiffUnavailable, "something else": mcp.DiffUnavailable,
	}
	for in, out := range want {
		p.lines, p.list = docker.LinesOut{Word: in}, docker.DiffList{Word: in}
		for _, file := range []string{"", "a.txt"} {
			got, _ := a.AgentDiff(context.Background(), mcp.AgentDiffQuery{Project: "shyntr", Workspace: "main", Agent: "a1", File: file})
			if got.Word != out || len(got.Files) != 0 || got.Patch != "" {
				t.Errorf("%q file %q: %+v", in, file, got)
			}
		}
	}
	p.lines = docker.LinesOut{Base: "b", Patch: []byte("+x\n"), Cut: true, New: true}
	got, _ := a.AgentDiff(context.Background(), mcp.AgentDiffQuery{Project: "shyntr", Workspace: "main", Agent: "a1", File: "src/a.go"})
	if got.Word != "" || got.Patch != "+x\n" || !got.PatchCut || !got.PatchNew || got.Base != "b" || p.gotPath != "src/a.go" || p.gotDir != "/work/a1" {
		t.Errorf("%+v path %q dir %q", got, p.gotPath, p.gotDir)
	}
}

// The Docker provider is what the Bridge runs with: it must satisfy the reader the adapter needs, or get_agent_diff would silently never be registered.
var _ agentDiffer = (*docker.Provider)(nil)
