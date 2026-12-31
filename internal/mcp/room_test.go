package mcp

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/reasontext"
)

// ROOM (D222, task #2759): list_projects, onboard_repository and list_catalog carry the room: the server's workspaces against its limit and, for a project, its own workspaces against
// its own number and a plain word when the next session would be refused. A refusal of create_session for the server's room names the workspaces that sleep, longest first.

type fakeRoom struct {
	server RoomCount
	rooms  map[string]ProjectRoom
	rows   []WorkspaceRow
	ok     bool
}

func (f fakeRoom) ServerRoom(context.Context) (RoomCount, bool) { return f.server, f.ok }
func (f fakeRoom) ProjectRoom(_ context.Context, p string) (ProjectRoom, bool) {
	r, ok := f.rooms[p]
	return r, ok && f.ok
}
func (f fakeRoom) Workspaces(context.Context) ([]WorkspaceRow, bool) { return f.rows, f.ok }

func fullRoom() fakeRoom {
	return fakeRoom{ok: true, server: RoomCount{Used: 8, Limit: 8, Room: 0},
		rooms: map[string]ProjectRoom{
			"shyntr":  {Project: &RoomCount{Used: 1, Limit: 1, Room: 0}, Next: RoomNext},
			"support": {Project: &RoomCount{Used: 0, Limit: 1, Room: 1}, Next: RoomNone, Reason: RoomServerFull, Sentence: "workspace_quota: this server has room for 8 workspaces"},
		}}
}

func TestListProjectsCarriesTheServersRoomAndEachProjectsOwn(t *testing.T) {
	reg := fakeLister{entries: []projects.Entry{
		{Name: "shyntr", Remote: "shyntr/shyntr", State: "cloned"}, {Name: "support", Remote: "shyntr/support", State: "session_ready"}, {Name: "x", Remote: "a/x", State: "registered"},
	}}
	_, call, raw := projectsClient(t, &ProjectsConfig{Registry: reg, Max: 50, Room: fullRoom()})
	out := call()
	if out.Workspaces == nil || *out.Workspaces != (RoomCount{Used: 8, Limit: 8, Room: 0}) {
		t.Fatalf("server room %+v", out.Workspaces)
	}
	if r := out.Projects[0].Room; r == nil || r.Next != "room" || r.Project == nil || *r.Project != (RoomCount{Used: 1, Limit: 1}) || r.Reason != "" {
		t.Errorf("shyntr: %+v", r)
	}
	if r := out.Projects[1].Room; r == nil || r.Next != "no_room" || r.Reason != "server_full" || !strings.Contains(r.Sentence, "room for 8 workspaces") || out.Projects[1].State != "session_ready" {
		t.Errorf("support: %+v (the state stays; the room says there is none)", r)
	}
	if out.Projects[2].Room != nil {
		t.Errorf("a project the source does not know has a room: %+v", out.Projects[2].Room)
	}
	if !strings.Contains(raw(), `"workspaces":{"limit":8,"room":0,"used":8}`) {
		t.Errorf("json %s", raw())
	}
	_, call2, raw2 := projectsClient(t, &ProjectsConfig{Registry: reg, Max: 50, Room: fakeRoom{}})
	if out := call2(); out.Workspaces != nil || out.Projects[0].Room != nil || strings.Contains(raw2(), `"room"`) {
		t.Errorf("a source that cannot say: %s", raw2())
	}
}

func TestARoomIsCleanedToItsClosedWordsAndBounds(t *testing.T) {
	r := cleanRoom(ProjectRoom{Project: &RoomCount{Used: -1, Limit: 99, Room: 5}, Next: "maybe", Reason: "/etc/passwd", Sentence: strings.Repeat("x", 900) + "\n"})
	if r.Next != "" || r.Reason != "" || len(r.Sentence) > 600 || strings.ContainsAny(r.Sentence, "\n") || r.Project != nil {
		t.Errorf("%+v", r)
	}
	if c, ok := cleanCount(RoomCount{Used: 3, Limit: 24, Room: 21}); !ok || c != (RoomCount{Used: 3, Limit: 24, Room: 21}) {
		t.Errorf("%+v", c)
	}
	if c, ok := cleanCount(RoomCount{Used: 30, Limit: 24, Room: 4}); !ok || c.Room != 0 {
		t.Errorf("room is never more than limit - used, never below 0: %+v", c)
	}
	for _, w := range []string{RoomServerFull, RoomDiskFree, RoomDiskSum, RoomMemory, RoomStarts, RoomUnknown} {
		if r := cleanRoom(ProjectRoom{Next: RoomNone, Reason: w}); r.Reason != w {
			t.Errorf("%s dropped", w)
		}
	}
}

func asleepRows(n int) []WorkspaceRow {
	var rows []WorkspaceRow
	for i := 0; i < n; i++ {
		rows = append(rows, WorkspaceRow{ID: "ws_" + strings.Repeat(string(rune('a'+i)), 26), Name: "main", Project: fmt.Sprintf("p%d", i), State: "stopped", LastUsed: fmt.Sprintf("2026-12-%02dT00:00:00Z", i+1), DiskGiB: 20})
	}
	return rows
}

func TestARefusalForTheServersRoomNamesTheSleepingWorkspacesLongestFirst(t *testing.T) {
	rows := append(asleepRows(10), WorkspaceRow{ID: "ws_" + strings.Repeat("r", 26), Name: "main", Project: "run", State: "running", DiskGiB: 20},
		WorkspaceRow{ID: "ws_" + strings.Repeat("q", 26), State: "stopped", LastUsed: "2026-12-20T00:00:00Z", DiskGiB: 5})
	s := &Server{Projects: &ProjectsConfig{Room: fakeRoom{ok: true, rows: rows}}}
	msg := s.withAsleep(context.Background(), "workspace_quota: the host already has 8 workspaces")
	for _, want := range []string{
		"workspace_quota: the host already has 8 workspaces",
		"Asleep, longest first: p0/main (asleep since 2026-12-01, 20 GiB disk), p1/main (asleep since 2026-12-02, 20 GiB disk)",
		"p7/main (asleep since 2026-12-08, 20 GiB disk)",
		"remove the ones you do not need on the Cirak console's Workspaces page",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("%q lacks %q", msg, want)
		}
	}
	if strings.Contains(msg, "p8/") || strings.Contains(msg, "run/") || strings.Count(msg, "asleep since") != 8 {
		t.Errorf("more than 8, or a running one: %q", msg)
	}
	first := &Server{Projects: &ProjectsConfig{Room: fakeRoom{ok: true, rows: append([]WorkspaceRow{rows[10]}, asleepRows(1)...)}}}
	if msg := first.withAsleep(context.Background(), "w"); strings.Contains(msg, "run/main") || !strings.Contains(msg, "p0/main") {
		t.Errorf("a running workspace is named asleep: %q", msg)
	}
	s2 := &Server{Projects: &ProjectsConfig{Room: fakeRoom{ok: true, rows: rows[10:]}}}
	if msg := s2.withAsleep(context.Background(), "w"); !strings.Contains(msg, "ws_"+strings.Repeat("q", 26)+" (no project, asleep since 2026-12-20, 5 GiB disk)") {
		t.Errorf("a workspace of no project: %q", msg)
	}
	if msg := (&Server{}).withAsleep(context.Background(), "w"); msg != "w" {
		t.Errorf("without a source: %q", msg)
	}
	bad := []WorkspaceRow{{ID: "ws_x", Name: "Main", Project: "../etc", State: "stopped", LastUsed: "yesterday"}}
	if msg := (&Server{Projects: &ProjectsConfig{Room: fakeRoom{ok: true, rows: bad}}}).withAsleep(context.Background(), "w"); msg != "w" {
		t.Errorf("a row outside the patterns is told: %q", msg)
	}
}

func TestTheQuotaAndDiskRefusalsOfCreateSessionNameTheSleepingWorkspaces(t *testing.T) {
	s := &Server{Projects: &ProjectsConfig{Room: fakeRoom{ok: true, rows: asleepRows(2)}}}
	for _, reason := range []string{"workspace_quota", "workspace_disk_full"} {
		err := s.workspaceRefusal(context.Background(), &WorkspaceError{Reason: reason})
		if err == nil || !strings.Contains(err.Error(), "Asleep, longest first: p0/main") {
			t.Errorf("%s: %v", reason, err)
		}
	}
	for _, reason := range []string{"workspace_host_full", ReasonWorkspacesFull, "invalid_spec"} {
		err := s.workspaceRefusal(context.Background(), &WorkspaceError{Reason: reason, Limit: 1})
		if err == nil || strings.Contains(err.Error(), "Asleep") {
			t.Errorf("%s names sleeping workspaces: %v", reason, err)
		}
	}
}

func TestOnboardRepositorySaysReadyButNoRoomWithoutRefusingTheClone(t *testing.T) {
	s := &Server{Projects: &ProjectsConfig{Registry: fakeLister{}, Max: 5, Onboarder: &fakeOnboarder{}, Room: fakeRoom{ok: true, server: RoomCount{Used: 8, Limit: 8},
		rooms: map[string]ProjectRoom{"shyntr": {Project: &RoomCount{Used: 0, Limit: 1}, Next: RoomNone, Reason: RoomServerFull, Sentence: "workspace_quota: full"}}}}}
	v, err := s.onboardCall(context.Background(), args{Name: "shyntr", Remote: "shyntr/shyntr", IdempotencyKey: "key-onboard-0001"})
	if err != nil {
		t.Fatalf("a full server refused the clone: %v", err)
	}
	out := v.(OnboardOutput)
	if out.State != "cloned" || out.Room == nil || out.Room.Next != RoomNone || out.Room.Reason != RoomServerFull || out.Workspaces == nil || out.Workspaces.Used != 8 {
		t.Errorf("%+v room %+v", out, out.Room)
	}
	s.Projects.Room = nil
	if v, _ := s.onboardCall(context.Background(), args{Name: "shyntr", Remote: "shyntr/shyntr", IdempotencyKey: "key-onboard-0002"}); v.(OnboardOutput).Room != nil {
		t.Error("a room without a source")
	}
}

func TestListCatalogCarriesTheServersRoomItsWorkspacesAndEachProjectsRoom(t *testing.T) {
	e := newCatalogEnv(t, nil)
	rows := append(asleepRows(2), WorkspaceRow{ID: "ws_" + strings.Repeat("z", 26), Name: "main", Project: "p0", Agents: 2, State: "running", LastUsed: "2026-12-30T10:00:00Z", DiskGiB: 20},
		WorkspaceRow{ID: "not-an-id", State: "running"})
	room := fakeRoom{ok: true, server: RoomCount{Used: 3, Limit: 24}, rows: rows,
		rooms: map[string]ProjectRoom{"api": {Project: &RoomCount{Used: 1, Limit: 1}, Next: RoomNext}}}
	e.s.Projects = &ProjectsConfig{Registry: fakeLister{}, Room: room}
	e.s.Catalog.Projects = fakeProjectList{in: []CatalogProject{{Name: "api", State: "bound"}, {Name: "web", State: "bindable"}}}
	c := e.mustCall(args{})
	if c.Room == nil || c.Room.Workspaces != (RoomCount{Used: 3, Limit: 24, Room: 21}) || len(c.Room.List) != 3 {
		t.Fatalf("room %+v", c.Room)
	}
	if w := c.Room.List[2]; w.Agents != 2 || w.State != "running" || w.Project != "p0" || w.DiskGiB != 20 {
		t.Errorf("row %+v", w)
	}
	if r := c.Projects[0].Room; r == nil || r.Next != RoomNext || c.Projects[1].Room != nil {
		t.Errorf("project rooms %+v %+v", c.Projects[0].Room, c.Projects[1].Room)
	}
	e.s.Projects.Room = nil
	if c := e.mustCall(args{}); c.Room != nil || c.Projects[0].Room != nil {
		t.Error("a room without a source")
	}
}

// Mutants of review: the bounds of a cleaned room and row that the tests above left loose.
func TestARoomsProjectCountAndARowsNameAreBounded(t *testing.T) {
	if r := cleanRoom(ProjectRoom{Project: &RoomCount{Used: 1, Limit: 20}, Next: RoomNext}); r.Project != nil {
		t.Errorf("a project's number above 16 (D136) is carried: %+v", r.Project)
	}
	if r := cleanRoom(ProjectRoom{Project: &RoomCount{Used: 1, Limit: 16}, Next: RoomNext}); r.Project == nil || r.Project.Room != 15 {
		t.Errorf("16 is a project's number: %+v", r.Project)
	}
	if _, ok := cleanRow(WorkspaceRow{ID: "ws_" + strings.Repeat("a", 26), Name: "main", State: "stopped"}); ok {
		t.Error("a name without a project is a row")
	}
	if _, ok := cleanRow(WorkspaceRow{ID: "ws_" + strings.Repeat("a", 26), State: "stopped"}); !ok {
		t.Error("a workspace of no project is not a row")
	}
}

// The start cap is not the server's room: its refusal names no sleeping workspace (removing one would not help).
func TestTheStartCapRefusalNamesNoSleepingWorkspace(t *testing.T) {
	s := &Server{Projects: &ProjectsConfig{Room: fakeRoom{ok: true, rows: asleepRows(2)}}}
	err := s.workspaceRefusal(context.Background(), &WorkspaceError{Reason: "workspace_quota", Detail: &reasontext.Detail{Quota: reasontext.QuotaStarts, Max: 20}})
	if err == nil || strings.Contains(err.Error(), "Asleep") {
		t.Errorf("the start cap names sleeping workspaces: %v", err)
	}
}

// Only the workspaces of projects this caller may see are named or listed (ADR-044); one of no project is the fixed owner's.
func TestAPersonIsToldOnlyTheWorkspacesOfTheirOwnProjects(t *testing.T) {
	old := personOf
	t.Cleanup(func() { personOf = old })
	reg := fakeLister{entries: []projects.Entry{{Name: "p0", Remote: "acme/p0"}, {Name: "p1", Remote: "acme/p1", Owner: "elif"}}}
	s := &Server{Projects: &ProjectsConfig{Registry: reg, Room: fakeRoom{ok: true, rows: append(asleepRows(2), WorkspaceRow{ID: "ws_" + strings.Repeat("q", 26), State: "stopped", DiskGiB: 5})}}}
	if rows, ok := s.visibleRows(context.Background()); !ok || len(rows) != 3 {
		t.Fatalf("the administrator sees %d", len(rows))
	}
	personOf = func(string) string { return "elif" }
	rows, ok := s.visibleRows(context.Background())
	if !ok || len(rows) != 1 || rows[0].Project != "p1" {
		t.Errorf("a person sees %+v", rows)
	}
	if msg := s.withAsleep(context.Background(), "workspace_quota: full"); strings.Contains(msg, "p0/main") || strings.Contains(msg, "no project") || !strings.Contains(msg, "p1/main") {
		t.Errorf("a person is told of others' workspaces: %q", msg)
	}
}
