package main

import (
	"context"
	"errors"
	"time"

	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/reasontext"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"github.com/nevzatcirak/cirak/internal/wsbind"
)

// ROOM (D222, task #2759): the Bridge's room for list_projects, onboard_repository and list_catalog. The room of a project's next session is asked with the functions that refuse it:
// a running workspace of the project has room (no workspace bound applies; a run's own gates speak at its start); a sleeping one asks the provider's RoomStart and the lifecycle
// manager's start cap; a project without a workspace asks RoomCreate (the server's count, the free disk, the disk sum, the memory of its first start) and the start cap.

type roomProvider interface {
	RoomCreate(ctx context.Context, template string, limits workspace.Limits) error
	RoomStart(ctx context.Context, id workspace.ID) error
	Census(ctx context.Context) (docker.Census, error)
}

type roomBinder interface {
	RootOf(name string) (string, error)
	LookupAll(ctx context.Context, root string) ([]workspace.Record, error)
	Admit(rec workspace.Record) error
}

type roomSource struct {
	p        roomProvider
	b        roomBinder
	tpl      string                                // the default template a new project's workspace is made of ("": none, a new project's room is not told)
	limitsOf func(project string) workspace.Limits // the project's own limits (LIMITS-1)
	maxWS    func(project string) int              // the project's own number of workspaces (D136)
	starts   func() (used, max int)                // the lifecycle manager's starts of the last hour; nil: no cap is known
	agents   func(id workspace.ID) int             // the agents of a workspace; nil: none counted
}

// newBridgeRoom is the room of the Bridge's runtime, or nil when its provider cannot answer room questions (a provider other than Docker).
func newBridgeRoom(rt *workspaceRuntime, b *wsbind.Binder) mcp.RoomSource {
	p, ok := rt.Provider().(roomProvider)
	if !ok || b == nil {
		return nil
	}
	src := &roomSource{p: p, b: b, tpl: rt.defaultTemplate, limitsOf: rt.Ensurer().projectLimitsOf, maxWS: rt.Ensurer().maxWorkspacesOf}
	if rt.life != nil && rt.life.mgr != nil {
		src.starts = rt.life.mgr.StartsInHour
	}
	var running func(workspace.ID, string) bool
	if ar := agentRunningOf(rt.Provider()); ar != nil {
		running = ar.AgentRunning
	}
	list := rt.Ensurer().catalogAgents(running)
	reg := rt.Registry()
	src.agents = func(id workspace.ID) int {
		ctx, cancel := context.WithTimeout(context.Background(), wsbind.RecordsBound)
		defer cancel()
		recs, err := reg.List(ctx)
		if err != nil {
			return 0
		}
		for _, r := range recs {
			if r.ID == id {
				return len(list(r))
			}
		}
		return 0
	}
	return src
}

func (s *roomSource) ServerRoom(ctx context.Context) (mcp.RoomCount, bool) {
	c, err := s.p.Census(ctx)
	if err != nil || c.Max < 1 {
		return mcp.RoomCount{}, false
	}
	return mcp.RoomCount{Used: c.Live, Limit: c.Max, Room: max(c.Max-c.Live, 0)}, true
}

func (s *roomSource) ProjectRoom(ctx context.Context, project string) (mcp.ProjectRoom, bool) {
	root, err := s.b.RootOf(project)
	if err != nil {
		return mcp.ProjectRoom{}, false
	}
	recs, err := s.b.LookupAll(ctx, root)
	if err != nil && !errors.Is(err, wsbind.ErrNotBound) {
		return mcp.ProjectRoom{}, false
	}
	var live []workspace.Record
	for _, r := range recs {
		if s.b.Admit(r) == nil {
			live = append(live, r)
		}
	}
	out := mcp.ProjectRoom{}
	if s.maxWS != nil {
		if n := s.maxWS(project); n >= 1 {
			out.Project = &mcp.RoomCount{Used: len(live), Limit: n, Room: max(n-len(live), 0)}
		}
	}
	var asked error
	switch {
	case hasRunning(live):
		out.Next = mcp.RoomNext
		return out, true
	case len(live) > 0:
		asked = s.p.RoomStart(ctx, defaultRecord(live).ID)
	default:
		if s.tpl == "" {
			return mcp.ProjectRoom{}, false // a create would be refused workspace_not_bound: no room is told
		}
		var lim workspace.Limits
		if s.limitsOf != nil {
			lim = s.limitsOf(project)
		}
		asked = s.p.RoomCreate(ctx, s.tpl, lim)
	}
	if asked == nil && s.starts != nil {
		if used, cap := s.starts(); cap > 0 && used >= cap {
			asked = &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonQuota, Detail: &reasontext.Detail{Quota: reasontext.QuotaStarts, Max: cap}}
		}
	}
	if asked == nil {
		out.Next = mcp.RoomNext
		return out, true
	}
	var we *workspace.Error
	if !errors.As(asked, &we) || we.Reason == "" {
		return mcp.ProjectRoom{}, false // the records could not be read: no room is guessed
	}
	out.Next, out.Reason, out.Sentence = mcp.RoomNone, roomWord(we), reasontext.Sentence(we.Reason, we.Detail)
	return out, true
}

// roomWord is the closed word of the bound a refusal was made against.
func roomWord(we *workspace.Error) string {
	switch {
	case we.Reason == workspace.ReasonQuota && we.Detail != nil && we.Detail.Quota == reasontext.QuotaCount:
		return mcp.RoomServerFull
	case we.Reason == workspace.ReasonQuota && we.Detail != nil && we.Detail.Quota == reasontext.QuotaFree:
		return mcp.RoomDiskFree
	case we.Reason == workspace.ReasonQuota && we.Detail != nil && we.Detail.Quota == reasontext.QuotaStarts:
		return mcp.RoomStarts
	case we.Reason == workspace.ReasonDiskFull:
		return mcp.RoomDiskSum
	case we.Reason == workspace.ReasonHostFull:
		return mcp.RoomMemory
	}
	return mcp.RoomUnknown
}

func hasRunning(recs []workspace.Record) bool {
	for _, r := range recs {
		if r.Status == workspace.StatusRunning {
			return true
		}
	}
	return false
}

// defaultRecord is the workspace a session of the project opens by default: main, else the first.
func defaultRecord(recs []workspace.Record) workspace.Record {
	for _, r := range recs {
		if r.Binding.Workspace == "" {
			return r
		}
	}
	return recs[0]
}

func (s *roomSource) Workspaces(ctx context.Context) ([]mcp.WorkspaceRow, bool) {
	c, err := s.p.Census(ctx)
	if err != nil {
		return nil, false
	}
	out := make([]mcp.WorkspaceRow, 0, len(c.Workspaces))
	for _, w := range c.Workspaces {
		row := mcp.WorkspaceRow{ID: string(w.ID), Name: w.Name, Project: w.Project, State: string(w.Status), DiskGiB: w.DiskGiB}
		if !w.UpdatedAt.IsZero() {
			row.LastUsed = w.UpdatedAt.UTC().Format(time.RFC3339)
		}
		if s.agents != nil {
			row.Agents = s.agents(w.ID)
		}
		out = append(out, row)
	}
	return out, true
}
