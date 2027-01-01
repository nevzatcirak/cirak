package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/overlay"
)

// STORE-3041 (#3077): the short job of an agent is kept in the workspace's record by the overlay store (SetShortJob) and read from it; there is no second file.

func jobStore(t *testing.T, ids ...string) (*overlay.Store, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := overlay.Open(dir, overlay.Options{Writer: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	for _, id := range ids {
		if err := st.PutWorkspace(context.Background(), overlay.WorkspaceRecord{ID: id, Template: "t", Root: "/r/p", State: "stopped", Project: "p", ProjectRemote: "o/p", RootIno: 7,
			CreatedAt: time.Unix(1, 0).UTC(), UpdatedAt: time.Unix(1, 0).UTC()}); err != nil {
			t.Fatal(err)
		}
	}
	return st, dir
}

func TestAShortJobIsReadFromTheRecordByWorkspaceAndAgent(t *testing.T) {
	st, _ := jobStore(t, k8sWS)
	ctx := context.Background()
	if got := shortJobsOf(st); len(got) != 0 {
		t.Fatalf("a new record has jobs: %v", got)
	}
	for _, c := range [][2]string{{"hopper", "Giriş sayfası"}, {"popper", "Tests"}, {"hopper", "Login"}} { // a new job replaces the old one
		if err := st.SetShortJob(ctx, k8sWS, c[0], c[1]); err != nil {
			t.Fatal(err)
		}
	}
	got := shortJobsOf(st)[k8sWS]
	if len(got) != 2 || got["hopper"] != "Login" || got["popper"] != "Tests" {
		t.Errorf("%v", got)
	}
}

func TestTheShortJobHasOneStoreAndNoSecondFile(t *testing.T) {
	r := newAgentRig(t)
	state := t.TempDir()
	r.e.state = state
	id := string(workspaceIDFor("b1", seedProject))
	st, _ := jobStore(t, id)
	r.e.setShortJob = st.SetShortJob
	if err := os.MkdirAll(filepath.Join(state, id), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := (createWorkspaces{e: r.e}).ProjectNamedWorkDir(mcp.WithShortJob(context.Background(), "Login"), seedProject, "", "", ""); err != nil {
		t.Fatal(err)
	}
	if shortJobsOf(st)[id]["main"] != "Login" {
		t.Fatalf("not in the record: %v", shortJobsOf(st))
	}
	filepath.Walk(state, func(p string, fi os.FileInfo, _ error) error {
		if fi != nil && strings.Contains(fi.Name(), "agent-jobs") {
			t.Errorf("a second store: %s", p)
		}
		return nil
	})
}

// a removed workspace's record takes nothing, however late the job
func TestARemovedWorkspacesRecordTakesNoShortJob(t *testing.T) {
	st, dir := jobStore(t, k8sWS)
	ctx := context.Background()
	if err := st.SetShortJob(ctx, k8sWS, "popper", "Xfooter"); err != nil {
		t.Fatal(err)
	}
	if err := st.PutWorkspace(ctx, overlay.WorkspaceRecord{ID: k8sWS, Template: "t", Root: "/r/p", State: "deleted", Project: "p", ProjectRemote: "o/p", RootIno: 7,
		CreatedAt: time.Unix(1, 0).UTC(), UpdatedAt: time.Unix(2, 0).UTC()}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetShortJob(ctx, k8sWS, "kindi", "Xlate"); err != nil {
		t.Fatal(err)
	}
	if got := shortJobsOf(st); len(got) != 0 {
		t.Errorf("a removed workspace has jobs: %v", got)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, overlay.WorkspacesFileName))
	if strings.Contains(string(raw), "Xfooter") || strings.Contains(string(raw), "Xlate") {
		t.Errorf("the registry still holds a job: %s", raw)
	}
}

// create_session's short_job reaches the map: the row of the agent carries the job read from the record, with the newest session
func TestAnAgentRowCarriesItsShortJobFromTheRecordAndItsNewestSession(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	state := t.TempDir()
	r.e.state = state
	const u = "11111111-2222-4333-8444-555555555555"
	id := string(workspaceIDFor("b1", seedProject))
	st, _ := jobStore(t, id)
	r.e.setShortJob, r.e.shortJobs = st.SetShortJob, func() map[string]map[string]string { return shortJobsOf(st) }
	if err := os.MkdirAll(filepath.Join(state, id), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := (createWorkspaces{e: r.e}).ProjectNamedWorkDir(mcp.WithShortJob(ctx, "Login"), seedProject, "", "", ""); err != nil {
		t.Fatal(err)
	}
	touch(t, filepath.Join(state, id, "claude", "projects", "-work-main", u+".jsonl"), time.Unix(2_000_000, 0))
	rows := r.e.projectWorkspaces(ctx, "api", nil)
	if len(rows) != 1 || len(rows[0].Agents) == 0 {
		t.Fatalf("%+v", rows)
	}
	if a := rows[0].Agents[0]; a.ShortJob != "Login" || a.Session != u {
		t.Errorf("%+v", a)
	}
	r.e.shortJobs = func() map[string]map[string]string {
		return map[string]map[string]string{"ws_bbbbbbbbbbbbbbbbbbbbbbbbbb": {"main": "Not mine"}, id: {"main": "Login"}, "ws_cccccccccccccccccccccccccc": {"main": "Nor mine"}}
	}
	for i := 0; i < 20; i++ { // the job of another workspace is never the row's
		if a := r.e.projectWorkspaces(ctx, "api", nil)[0].Agents[0]; a.ShortJob != "Login" {
			t.Fatalf("%+v", a)
		}
	}
	r.e.shortJobs = nil // no source: no job, the page as it was
	if a := r.e.projectWorkspaces(ctx, "api", nil)[0].Agents[0]; a.ShortJob != "" {
		t.Errorf("a job from nowhere: %+v", a)
	}
}

func TestTheNewestSessionOfAnAgentComesFromTheSameWalkAsItsLastRun(t *testing.T) {
	cd := t.TempDir()
	d := filepath.Join(cd, "projects")
	old, newer := time.Unix(1_000_000, 0), time.Unix(2_000_000, 0)
	const u1, u2 = "11111111-2222-4333-8444-555555555555", "66666666-7777-4888-8999-aaaaaaaaaaaa"
	touch(t, filepath.Join(d, "-work-hopper", u1+".jsonl"), old)
	touch(t, filepath.Join(d, "-work-hopper", u2+".jsonl"), newer)
	touch(t, filepath.Join(d, "-work-popper", "not-a-uuid.jsonl"), newer)
	times, sess := lastRunsAndSessions(cd, []string{"hopper", "popper"}, 2)
	if !times["hopper"].Equal(newer) || sess["hopper"] != u2 {
		t.Errorf("hopper %v %q", times["hopper"], sess["hopper"])
	}
	if _, ok := sess["popper"]; ok || !times["popper"].Equal(newer) {
		t.Errorf("a transcript whose name is not a uuid is a run but no session: %v %v", times["popper"], sess)
	}
	if only := lastRunByAgent(cd, []string{"hopper", "popper"}, 2); len(only) != 2 {
		t.Errorf("lastRunByAgent %v", only)
	}
}

// the agent of layout 1 (the repository is work/ itself) is kept as "main"; LIVE-3 (#3081 P3-1): the workspace really is of layout 1 (a seeder without layout 2), not a layout-2 agent named main
func TestTheJobOfTheOneAgentOfAnOlderWorkspaceIsKeptAsMain(t *testing.T) {
	r := newAgentRig(t)
	r.e.seeder.layout2 = false // an older workspace: seeded before layout 2, its one agent is work/ itself
	id := string(workspaceIDFor("b1", seedProject))
	st, _ := jobStore(t, id)
	r.e.setShortJob = st.SetShortJob
	r.e.state = t.TempDir()
	_, _, v, err := (createWorkspaces{e: r.e}).ProjectNamedWorkDir(mcp.WithShortJob(context.Background(), "Login"), seedProject, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if v.Dir != "/work" {
		t.Fatalf("not a workspace of layout 1: its directory is %q", v.Dir)
	}
	if got := shortJobsOf(st)[id]; len(got) != 1 || got["main"] != "Login" {
		t.Errorf("%v", got)
	}
}
