package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/reasontext"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"github.com/nevzatcirak/cirak/internal/wsbind"
)

// ROOM (D222, task #2759): the Bridge's room source asks the provider with the functions that refuse (RoomCreate, RoomStart), the lifecycle manager's start cap, and the census.

type fakeRoomProvider struct {
	create, start error
	census        docker.Census
	censusErr     error
	asked         []string
}

func (f *fakeRoomProvider) RoomCreate(_ context.Context, tpl string, l workspace.Limits) error {
	f.asked = append(f.asked, "create:"+tpl)
	return f.create
}
func (f *fakeRoomProvider) RoomStart(_ context.Context, id workspace.ID) error {
	f.asked = append(f.asked, "start:"+string(id))
	return f.start
}
func (f *fakeRoomProvider) Census(context.Context) (docker.Census, error) {
	return f.census, f.censusErr
}

type fakeRoomBinder struct{ recs map[string][]workspace.Record }

func (f fakeRoomBinder) RootOf(name string) (string, error) { return "/clones/" + name, nil }
func (f fakeRoomBinder) LookupAll(_ context.Context, root string) ([]workspace.Record, error) {
	if r, ok := f.recs[root]; ok {
		return r, nil
	}
	return nil, wsbind.ErrNotBound
}
func (f fakeRoomBinder) Admit(workspace.Record) error { return nil }

const roomA, roomB = workspace.ID("ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"), workspace.ID("ws_bbbbbbbbbbbbbbbbbbbbbbbbbb")

func newRoomSource(p *fakeRoomProvider, recs map[string][]workspace.Record) *roomSource {
	return &roomSource{p: p, b: fakeRoomBinder{recs: recs}, tpl: "go-worker",
		limitsOf: func(string) workspace.Limits { return workspace.Limits{} }, maxWS: func(string) int { return 1 },
		starts: func() (int, int) { return 0, 20 }}
}

func TestTheRoomOfAProjectWithoutAWorkspaceIsTheCreatesAndOfASleepingOneTheStarts(t *testing.T) {
	ctx := context.Background()
	p := &fakeRoomProvider{census: docker.Census{Live: 8, Max: 8}}
	src := newRoomSource(p, map[string][]workspace.Record{
		"/clones/run":   {{ID: roomA, Status: workspace.StatusRunning, Binding: workspace.Binding{Project: "run"}}},
		"/clones/sleep": {{ID: roomB, Status: workspace.StatusStopped, Binding: workspace.Binding{Project: "sleep"}}},
	})
	if c, ok := src.ServerRoom(ctx); !ok || c != (mcp.RoomCount{Used: 8, Limit: 8, Room: 0}) {
		t.Fatalf("server %+v %v", c, ok)
	}
	if r, ok := src.ProjectRoom(ctx, "run"); !ok || r.Next != mcp.RoomNext || r.Project == nil || *r.Project != (mcp.RoomCount{Used: 1, Limit: 1}) || len(p.asked) != 0 {
		t.Errorf("a running workspace: %+v %v asked %v", r, ok, p.asked)
	}
	if r, _ := src.ProjectRoom(ctx, "sleep"); r.Next != mcp.RoomNext || len(p.asked) != 1 || p.asked[0] != "start:"+string(roomB) {
		t.Errorf("a sleeping workspace: %+v asked %v", r, p.asked)
	}
	p.create = &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonQuota, Detail: &reasontext.Detail{Quota: reasontext.QuotaCount, Count: 8, Max: 8}}
	r, ok := src.ProjectRoom(ctx, "new")
	if !ok || r.Next != mcp.RoomNone || r.Reason != mcp.RoomServerFull || r.Project == nil || r.Project.Used != 0 || !strings.Contains(r.Sentence, "this server already has 8 workspaces") || p.asked[len(p.asked)-1] != "create:go-worker" {
		t.Errorf("a new project on a full server: %+v asked %v", r, p.asked)
	}
}

func TestEveryBoundHasItsOwnWord(t *testing.T) {
	ctx := context.Background()
	for want, err := range map[string]error{
		mcp.RoomServerFull: &workspace.Error{Reason: workspace.ReasonQuota, Detail: &reasontext.Detail{Quota: reasontext.QuotaCount, Count: 8, Max: 8}},
		mcp.RoomDiskFree:   &workspace.Error{Reason: workspace.ReasonQuota, Detail: &reasontext.Detail{Quota: reasontext.QuotaFree, FreeGiB: 3, NeedGiB: 40}},
		mcp.RoomDiskSum:    &workspace.Error{Reason: workspace.ReasonDiskFull, Detail: &reasontext.Detail{Used: 100, Own: 20, Bound: 100}},
		mcp.RoomMemory:     &workspace.Error{Reason: workspace.ReasonHostFull, Detail: &reasontext.Detail{Used: 6000, Own: 4096, Bound: 6000}},
		mcp.RoomUnknown:    &workspace.Error{Reason: workspace.ReasonImage},
	} {
		src := newRoomSource(&fakeRoomProvider{create: err}, nil)
		r, ok := src.ProjectRoom(ctx, "new")
		if !ok || r.Next != mcp.RoomNone || r.Reason != want || r.Sentence == "" && want != mcp.RoomUnknown {
			t.Errorf("%s: %+v", want, r)
		}
	}
	src := newRoomSource(&fakeRoomProvider{}, nil)
	src.starts = func() (int, int) { return 20, 20 }
	if r, _ := src.ProjectRoom(ctx, "new"); r.Reason != mcp.RoomStarts || !strings.Contains(r.Sentence, "20 workspaces") {
		t.Errorf("the start cap: %+v", r)
	}
	// FIX-2823 P2-1 (#2835): the edge. The manager refuses a start when the starts of the last hour are AT the cap (`len(starts) >= cap`), so the room is told "no" at exactly the cap and "yes" one below it
	// and above it is "no" too: a refusal one start late would say room where the manager refuses.
	for _, c := range []struct {
		used, cap int
		room      bool
	}{{18, 20, true}, {19, 20, true}, {20, 20, false}, {21, 20, false}, {0, 1, true}, {1, 1, false}} {
		u, k := c.used, c.cap
		src.starts = func() (int, int) { return u, k }
		r, ok := src.ProjectRoom(ctx, "new")
		if !ok || (r.Next == mcp.RoomNext) != c.room || (!c.room && r.Reason != mcp.RoomStarts) {
			t.Errorf("%d of %d starts: %+v (room %v)", c.used, c.cap, r, c.room)
		}
	}
	src.starts = func() (int, int) { return 50, 0 } // no cap
	if r, _ := src.ProjectRoom(ctx, "new"); r.Next != mcp.RoomNext {
		t.Errorf("no cap: %+v", r)
	}
	if _, ok := newRoomSource(&fakeRoomProvider{create: errors.New("registry unreadable")}, nil).ProjectRoom(ctx, "new"); ok {
		t.Error("a registry that cannot be read is a room")
	}
	src.tpl = ""
	if _, ok := src.ProjectRoom(ctx, "new"); ok {
		t.Error("without a default template a new project's room is told")
	}
}

func TestTheWorkspacesOfTheRoomComeFromTheCensusWithTheirAgents(t *testing.T) {
	at := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
	p := &fakeRoomProvider{census: docker.Census{Live: 2, Max: 24, Workspaces: []docker.CensusEntry{
		{ID: roomB, Status: workspace.StatusStopped, UpdatedAt: at, DiskGiB: 5},
		{ID: roomA, Project: "api", Name: "main", Status: workspace.StatusRunning, UpdatedAt: at.Add(time.Hour), DiskGiB: 20},
	}}}
	src := newRoomSource(p, nil)
	src.agents = func(id workspace.ID) int {
		if id == roomA {
			return 3
		}
		return 0
	}
	rows, ok := src.Workspaces(context.Background())
	if !ok || len(rows) != 2 {
		t.Fatalf("%+v %v", rows, ok)
	}
	if rows[0] != (mcp.WorkspaceRow{ID: string(roomB), State: "stopped", LastUsed: "2026-12-20T08:00:00Z", DiskGiB: 5}) {
		t.Errorf("first %+v", rows[0])
	}
	if rows[1] != (mcp.WorkspaceRow{ID: string(roomA), Name: "main", Project: "api", Agents: 3, State: "running", LastUsed: "2026-12-20T09:00:00Z", DiskGiB: 20}) {
		t.Errorf("second %+v", rows[1])
	}
	p.censusErr = errors.New("x")
	if _, ok := src.Workspaces(context.Background()); ok {
		t.Error("a census that failed is a list")
	}
	if _, ok := src.ServerRoom(context.Background()); ok {
		t.Error("a census that failed is a room")
	}
}

// The wiring gives list_projects, onboard_repository and list_catalog the room (source pin: wireProjectBindings needs a projects registry and a runtime).
func TestTheWiringGivesTheProjectsToolsTheRoom(t *testing.T) {
	if s := mustRead(t, "workspacebind.go"); !strings.Contains(s, "pw.room = newBridgeRoom(rt, b)") {
		t.Error("workspacebind.go does not make the room source")
	}
	if s := mustRead(t, "projects.go"); !strings.Contains(s, "s.Projects.Room = w.room") {
		t.Error("projects.go does not give the projects tools the room")
	}
}

// The Workspaces page's limit is the provider's census (max_workspaces); a census that fails leaves it unknown, and the list is still shown.
func TestTheWorkspacesPageTakesTheServersLimitFromTheCensus(t *testing.T) {
	p := &workspacePages{now: time.Now, views: fakeViewer{}, census: func(context.Context) (docker.Census, error) { return docker.Census{Live: 3, Max: 24}, nil }}
	m, err := p.Workspaces(context.Background())
	if err != nil || m.Limit != 24 {
		t.Fatalf("%+v %v", m, err)
	}
	p.census = func(context.Context) (docker.Census, error) { return docker.Census{}, errors.New("x") }
	if m, err := p.Workspaces(context.Background()); err != nil || m.Limit != 0 {
		t.Errorf("a census that failed: %+v %v", m, err)
	}
	if !strings.Contains(mustRead(t, "workspacepages.go"), "census: censusOf(rt.provider),") {
		t.Error("the pages are not given the provider's census")
	}
}
