package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/mcp"
)

// LIVE-1 (#3001, D245 item 8): the short job of an agent is kept with the agent, in a closed-shape file of the workspace's state directory.

func TestAShortJobIsKeptWithTheAgentAndReadBack(t *testing.T) {
	dir := t.TempDir()
	if got := readShortJobs(dir); len(got) != 0 {
		t.Fatalf("a new workspace has jobs: %v", got)
	}
	if err := writeShortJob(dir, "hopper", "Giriş sayfası"); err != nil {
		t.Fatal(err)
	}
	if err := writeShortJob(dir, "popper", "Tests"); err != nil {
		t.Fatal(err)
	}
	if err := writeShortJob(dir, "hopper", "Login"); err != nil { // a new job replaces the old one
		t.Fatal(err)
	}
	if err := writeShortJob(dir, "kindi", ""); err != nil { // none: nothing changes
		t.Fatal(err)
	}
	got := readShortJobs(dir)
	if len(got) != 2 || got["hopper"] != "Login" || got["popper"] != "Tests" {
		t.Errorf("%v", got)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 || ents[0].Name() != shortJobsFile {
		t.Errorf("a temp file was left: %v", ents)
	}
}

func TestOnlyAValidJobOfAValidAgentIsWrittenAndOnlyThatIsRead(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct{ agent, job string }{
		{"../x", "Tests"}, {"", "Tests"}, {"Hopper", "Tests"}, {"hopper", strings.Repeat("a", 19)}, {"hopper", "two\nlines"}, {"hopper", "   "}, {"hopper", "bad\x1b"}, {"hopper", "fix/login"}, {"hopper", " fix "}, // FIX-3035 P2-3: a job the live address would not show is not written,
	} {
		if err := writeShortJob(dir, c.agent, c.job); err == nil {
			t.Errorf("%q %q was written", c.agent, c.job)
		}
	}
	// a file that was edited by hand: what is not valid is not read, never cut
	raw := `{"hopper":"` + strings.Repeat("a", 30) + `","popper":"Tests","Bad Name":"x","kindi":"a\nb"}`
	if err := os.WriteFile(filepath.Join(dir, shortJobsFile), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readShortJobs(dir); len(got) != 1 || got["popper"] != "Tests" {
		t.Errorf("%v", got)
	}
	// not JSON, too big and a link: nothing
	for name, setup := range map[string]func(string){
		"not json": func(d string) { _ = os.WriteFile(filepath.Join(d, shortJobsFile), []byte("nope"), 0o600) },
		"too big": func(d string) {
			_ = os.WriteFile(filepath.Join(d, shortJobsFile), []byte(`{"popper":"Tests","pad":"`+strings.Repeat("x", maxJobFile)+`"}`), 0o600)
		},
		"a link": func(d string) {
			_ = os.WriteFile(filepath.Join(d, "real"), []byte(`{"popper":"Tests"}`), 0o600)
			_ = os.Symlink(filepath.Join(d, "real"), filepath.Join(d, shortJobsFile))
		},
	} {
		d := t.TempDir()
		setup(d)
		if got := readShortJobs(d); len(got) != 0 {
			t.Errorf("%s: %v", name, got)
		}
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

func TestAnAgentRowCarriesItsShortJobAndNewestSession(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	state := t.TempDir()
	r.e.state = state
	const u = "11111111-2222-4333-8444-555555555555"
	id := workspaceIDFor("b1", seedProject)
	if err := os.MkdirAll(filepath.Join(state, string(id)), 0o755); err != nil {
		t.Fatal(err)
	}
	cw := createWorkspaces{e: r.e}
	if _, _, _, err := cw.ProjectNamedWorkDir(mcp.WithShortJob(ctx, "Login"), seedProject, "", "", ""); err != nil { // create_session's short_job reaches the source with the context
		t.Fatal(err)
	}
	touch(t, filepath.Join(state, string(id), "claude", "projects", "-work-main", u+".jsonl"), time.Unix(2_000_000, 0))
	rows := r.e.projectWorkspaces(ctx, "api", nil)
	if len(rows) != 1 || len(rows[0].Agents) == 0 {
		t.Fatalf("%+v", rows)
	}
	a := rows[0].Agents[0]
	if a.ShortJob != "Login" || a.Session != u {
		t.Errorf("%+v", a)
	}
}
