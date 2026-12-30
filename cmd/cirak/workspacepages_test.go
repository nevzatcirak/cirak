package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/console"
	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
)

type fakeViewer struct {
	vs  []workspace.View
	err error
}

func (f fakeViewer) View(context.Context, workspace.ID) (workspace.View, error) {
	return workspace.View{}, errors.New("not used")
}
func (f fakeViewer) List(context.Context) ([]workspace.View, error) { return f.vs, f.err }

func TestWorkspacePagesAreNilWithoutTheDockerProviderOrARuntime(t *testing.T) {
	for name, env := range map[string]func(string) string{
		"unset": func(string) string { return "" },
		"host":  func(k string) string { return map[string]string{"CIRAK_WORKSPACE_PROVIDER": "host"}[k] },
	} {
		if s := workspacePagesSource(env, &workspaceRuntime{}); s != nil {
			t.Errorf("%s: a source without the docker provider: %T", name, s)
		}
	}
	docker := func(k string) string { return map[string]string{"CIRAK_WORKSPACE_PROVIDER": "docker"}[k] }
	if s := workspacePagesSource(docker, nil); s != nil {
		t.Errorf("a source without a runtime: %T", s)
	}
	if s := workspacePagesSource(docker, &workspaceRuntime{}); s != nil {
		t.Errorf("a source with a runtime that has no registry or provider: %T", s)
	}
}

func TestWorkspacePagesTurnTheReadModelIntoPlainRowsAndDropADeletedOne(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	p := &workspacePages{now: func() time.Time { return now }, views: fakeViewer{vs: []workspace.View{
		{ID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "acme", Template: "standard", Record: workspace.StatusRunning, Daemon: workspace.StatusRunning, DaemonKnown: true, LastUse: now.Add(-time.Hour),
			SessionsKnown: true, Sessions: 2, SessionsRunning: 1, Profile: "default", ProfileVersion: 3, ProfileStale: true, ProfileFiles: []string{"github_token"}},
		{ID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", Name: "gone", Record: workspace.StatusDeleted, Daemon: workspace.StatusUnknown},
	}}}
	m, err := p.Workspaces(context.Background())
	if err != nil || len(m.Rows) != 1 || !m.Now.Equal(now) {
		t.Fatalf("%+v %v", m, err)
	}
	r := m.Rows[0]
	want := dashboard.WorkspaceRow{ID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", Name: "acme", Template: "standard", Record: "running", Daemon: "running", DaemonKnown: true, LastUse: now.Add(-time.Hour),
		SessionsKnown: true, Sessions: 2, SessionsRunning: 1, Profile: "default", ProfileVersion: 3, ProfileStale: true, ProfileFiles: []string{"github_token"}}
	if r.ID != want.ID || r.Name != want.Name || r.Record != want.Record || r.Daemon != want.Daemon || !r.DaemonKnown || r.Sessions != 2 || r.SessionsRunning != 1 || !r.ProfileStale ||
		r.Profile != "default" || r.ProfileVersion != 3 || len(r.ProfileFiles) != 1 || !r.LastUse.Equal(want.LastUse) || r.Reason != "" {
		t.Errorf("row %+v", r)
	}
}

func TestWorkspacePagesNeverCarryTheReadersErrorText(t *testing.T) {
	p := &workspacePages{now: time.Now, views: fakeViewer{err: errors.New("open /var/lib/cirak/ws-state/workspaces.json: canary")}}
	_, err := p.Workspaces(context.Background())
	if err == nil || strings.Contains(err.Error(), "canary") || strings.Contains(err.Error(), "/var/lib") {
		t.Errorf("error %v", err)
	}
}

// The record of the slice says what it does (task #1795): read-only, no script, 404 without docker, the caps measured.
func TestTheA6RecordSaysWhatTF1bBuilt(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-038-A6-workspace-pages-in-the-console.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"## As built: TF1b", "no `POST` template for workspaces exists", "answer `404`", "TF1b-DQ-1", "32 402", "Reason not recorded.", "The browser check was not run"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("the A6 record lacks %q", want)
		}
	}
}

// WS-CLEAN-2 (ADR-038 A12 section 4): the page of one workspace reads that workspace's cache from the provider (CacheState) with a bound of its own, and says that the clear is
// on only when the console's workspaces socket is configured and the runtime has its manager. A reader's error carries no text to the page.
func TestWorkspacePagesReadOneWorkspacesCacheWithABound(t *testing.T) {
	var gotDeadline time.Duration
	p := &workspacePages{now: time.Now, views: fakeViewer{}, clearOn: true, cache: func(ctx context.Context, id workspace.ID) (docker.CacheState, error) {
		if d, ok := ctx.Deadline(); ok {
			gotDeadline = time.Until(d)
		}
		if id != "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa" {
			t.Errorf("the cache of %s was read", id)
		}
		return docker.CacheState{Mounted: true, Bytes: 42, Limit: 100, Full: false}, nil
	}}
	c, err := p.WorkspaceCache(context.Background(), "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa")
	if err != nil || c != (dashboard.WorkspaceCache{Mounted: true, Bytes: 42, Limit: 100, ClearOn: true}) {
		t.Fatalf("%+v %v", c, err)
	}
	if gotDeadline <= 0 || gotDeadline > pageCacheWalk {
		t.Errorf("the walk has no bound of its own: %v", gotDeadline)
	}
	if _, err := p.WorkspaceCache(context.Background(), "ws_../x"); err == nil {
		t.Error("an ID of another shape was read")
	}
	p.cache = func(context.Context, workspace.ID) (docker.CacheState, error) {
		return docker.CacheState{}, errors.New("dial /run/cirak-ws-sock: canary")
	}
	if _, err := p.WorkspaceCache(context.Background(), "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"); err == nil || strings.Contains(err.Error(), "canary") {
		t.Errorf("error %v", err)
	}
	var _ dashboard.WorkspaceCacheReader = (*workspacePages)(nil)
	var _ dashboard.WorkspaceRemoveSwitch = (*workspacePages)(nil)
	if !(&workspacePages{clearOn: true}).RemoveOn() || (&workspacePages{}).RemoveOn() {
		t.Error("the console's removal is not on with the socket and the manager, or is on without them")
	}
	if !workspaceClearOn(func(k string) string { return map[string]string{console.EnvWorkspacesSocket: "/run/cirak/ws.sock"}[k] }, &workspaceRuntime{life: &workspaceLife{mgr: &wslife.Manager{}}}) {
		t.Error("the clear is off with the socket set and a manager")
	}
	if workspaceClearOn(func(string) string { return "" }, &workspaceRuntime{life: &workspaceLife{mgr: &wslife.Manager{}}}) || workspaceClearOn(func(k string) string { return "/x" }, &workspaceRuntime{}) {
		t.Error("the clear is on without the socket or without a manager")
	}
	// AGENT-ARCHIVE-BTN: the project page's archive button needs the same switch AND an artifact directory (the export's home)
	sock := func(k string) string { return map[string]string{console.EnvWorkspacesSocket: "/run/cirak/ws.sock"}[k] }
	if !agentArchiveOn(sock, &workspaceRuntime{life: &workspaceLife{mgr: &wslife.Manager{}}, artifactDir: "/srv/cirak/artifacts"}) ||
		agentArchiveOn(sock, &workspaceRuntime{life: &workspaceLife{mgr: &wslife.Manager{}}}) ||
		agentArchiveOn(func(string) string { return "" }, &workspaceRuntime{life: &workspaceLife{mgr: &wslife.Manager{}}, artifactDir: "/srv/cirak/artifacts"}) {
		t.Error("the archive switch")
	}
}

// STOP-BTN (task #2123): the list of the pages says whether the Start and Stop buttons are on, by the same switch as Clear downloads (the workspaces socket and a manager).
func TestWorkspacePagesSayWhetherTheStartAndStopButtonsAreOn(t *testing.T) {
	for _, on := range []bool{true, false} {
		p := &workspacePages{now: time.Now, views: fakeViewer{}, clearOn: on}
		m, err := p.Workspaces(context.Background())
		if err != nil || m.ActionsOn != on {
			t.Errorf("clearOn %v: ActionsOn %v err %v", on, m.ActionsOn, err)
		}
	}
}

// D212: the editor can open only when the Bridge's relay is on AND the workspace's template has apps.code_server; the row says so.
func TestAWorkspaceRowSaysWhetherItsEditorCanOpen(t *testing.T) {
	const body = `"version":3,"harnesses":["claudecode"],"limits":{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20},"provider":"docker","toolchain":{"source":"preset","preset":"go"}`
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":2,"templates":{"with":{` + body + `,"apps":{"code_server":true}},"without":{` + body + `}}}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		relay    bool
		template string
		want     bool
	}{{true, "with", true}, {true, "without", false}, {true, "gone", false}, {false, "with", false}, {false, "without", false}} {
		p := &workspacePages{editor: editorOfRuntime(&workspaceRuntime{codeRelay: c.relay, templates: ts})}
		if got := p.editorOn(c.template); got != c.want {
			t.Errorf("relay %v, template %q: %v, want %v", c.relay, c.template, got, c.want)
		}
	}
	if (&workspacePages{}).editorOn("with") {
		t.Error("a source with no editor rule says the editor can open")
	}
	now := time.Unix(1_800_000_000, 0)
	p := &workspacePages{now: func() time.Time { return now }, editor: func(s string) bool { return s == "with" }, views: fakeViewer{vs: []workspace.View{{ID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", Template: "with", Record: workspace.StatusRunning}, {ID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", Template: "without", Record: workspace.StatusRunning}}}}
	m, err := p.Workspaces(context.Background())
	if err != nil || len(m.Rows) != 2 || !m.Rows[0].Editor || m.Rows[1].Editor {
		t.Errorf("rows %+v err %v", m.Rows, err)
	}
}
