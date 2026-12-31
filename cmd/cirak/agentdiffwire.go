package main

import (
	"context"

	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// AGENT-DIFF (task #2752): get_agent_diff's reader. It resolves the project's workspace and the agent's folder from the Bridge's own records (never from Chat) and reads the agent's copy by the
// provider's reads (CHANGED-LINES-2): inside the running container, fixed argv, never starting anything.

type agentDiffer interface {
	AgentLines(ctx context.Context, id workspace.ID, dir, path string) docker.LinesOut
	AgentDiffList(ctx context.Context, id workspace.ID, dir string) docker.DiffList
}

func agentDiffOf(p workspace.Provider) agentDiffer {
	if c, ok := p.(agentDiffer); ok {
		return c
	}
	return nil
}

type agentDiffAdapter struct {
	prov   agentDiffer
	binder projectWorkspaceBinder
	agents func(rec workspace.Record) []mcp.CatalogAgent
}

var diffWords = map[string]string{
	docker.LinesStopped: mcp.DiffStopped, docker.LinesNoBase: mcp.DiffNoBase, docker.LinesNoGit: mcp.DiffNoGit,
	docker.LinesNoChange: mcp.DiffNoChange, docker.LinesBinary: mcp.DiffBinary, docker.LinesFailed: mcp.DiffUnavailable,
}

func diffWord(w string) string {
	if m, ok := diffWords[w]; ok {
		return m
	}
	return mcp.DiffUnavailable
}

// target is the workspace's id and the agent's folder, or ok=false when the project has no live workspace of that name or the workspace no agent of that name.
func (a *agentDiffAdapter) target(ctx context.Context, project, ws, agent string) (workspace.ID, string, bool) {
	root, err := a.binder.RootOf(project)
	if err != nil {
		return "", "", false
	}
	recs, err := a.binder.LookupAll(ctx, root)
	if err != nil {
		return "", "", false
	}
	for _, rec := range recs {
		name := rec.Binding.Workspace
		if name == "" {
			name = "main"
		}
		if rec.Binding.Project != project || name != ws || rec.Status == workspace.StatusDeleted {
			continue
		}
		for _, ag := range a.agents(rec) {
			if ag.Name == agent {
				return rec.ID, ag.Directory, true
			}
		}
	}
	return "", "", false
}

func (a *agentDiffAdapter) AgentDiff(ctx context.Context, q mcp.AgentDiffQuery) (mcp.AgentDiffAnswer, error) {
	id, dir, ok := a.target(ctx, q.Project, q.Workspace, q.Agent)
	if !ok {
		return mcp.AgentDiffAnswer{Word: mcp.DiffNotFound}, nil
	}
	if q.File != "" {
		r := a.prov.AgentLines(ctx, id, dir, q.File)
		if r.Word != "" {
			return mcp.AgentDiffAnswer{Word: diffWord(r.Word), Base: r.Base}, nil
		}
		return mcp.AgentDiffAnswer{Base: r.Base, Patch: string(r.Patch), PatchCut: r.Cut, PatchNew: r.New, PatchSize: len(r.Patch)}, nil
	}
	l := a.prov.AgentDiffList(ctx, id, dir)
	if l.Word != "" {
		return mcp.AgentDiffAnswer{Word: diffWord(l.Word), Base: l.Base}, nil
	}
	out := mcp.AgentDiffAnswer{Base: l.Base, FilesCut: l.Cut, Left: l.Left, Unknown: l.Unknown}
	for _, f := range l.Files {
		out.Files = append(out.Files, mcp.AgentDiffFileInfo{Path: f.Path, Added: f.Added, Removed: f.Removed, LinesKnown: f.LinesKnown, New: f.New, Binary: f.Binary, Committed: f.Committed, CommittedUnknown: f.CommittedUnknown})
	}
	return out, nil
}

// wireAgentDiff registers get_agent_diff when the provider can read an agent's copy and the workspaces' records are there. It is read-only, so it is registered in a read-only process too.
func wireAgentDiff(s *mcp.Server, pw *projectsWiring, rt *workspaceRuntime) {
	if s == nil || s.Projects == nil || pw == nil || rt == nil {
		return
	}
	prov, ens := agentDiffOf(rt.Provider()), rt.Ensurer()
	if prov == nil || ens == nil {
		return
	}
	b, ok := ens.binder.(projectWorkspaceBinder)
	if !ok {
		return
	}
	run := agentRunningOf(rt.Provider())
	running := func(id workspace.ID, dir string) bool { return run != nil && run.AgentRunning(id, dir) }
	s.Projects.AgentDiff = &agentDiffAdapter{prov: prov, binder: b, agents: ens.catalogAgents(running)}
}
