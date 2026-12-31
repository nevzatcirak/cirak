package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/cleanup"
	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/workstate"
)

const cleanWS = "ws_abcdefghijklmnopqrstuvwxyz"

type cleanWork struct {
	live, stopped  workstate.Work
	liveOK, stopOK bool
	asked          []string
}

func (c *cleanWork) AgentWork(_ context.Context, _ workspace.ID, dir, _ string, _ bool) (workstate.Work, bool) {
	c.asked = append(c.asked, "live "+dir)
	return c.live, c.liveOK
}
func (c *cleanWork) StoppedWork(_ workspace.ID, dir string) (workstate.Work, time.Time, bool) {
	c.asked = append(c.asked, "stopped "+dir)
	return c.stopped, time.Time{}, c.stopOK
}

type cleanRemover struct {
	names []string
	err   error
	res   projects.RemoveResult
}

func (r *cleanRemover) Remove(_ context.Context, name string) (projects.RemoveResult, *projects.Error) {
	r.names = append(r.names, name)
	var pe *projects.Error
	if errors.As(r.err, &pe) {
		return r.res, pe
	}
	return r.res, nil
}

func cleanRig(status workspace.Status, agents []dashboard.ProjectAgentRow) (*cleanupWorld, *cleanWork) {
	wk := &cleanWork{}
	w := &cleanupWorld{
		project: func(n string) (string, bool) { return "acme/shyntr|2026-12-01T00:00:00Z", n == "shyntr" },
		records: func(context.Context) ([]workspace.Record, error) {
			return []workspace.Record{{ID: workspace.ID(cleanWS), Status: status, Binding: workspace.Binding{Project: "shyntr"}}, {ID: "ws_deleteddeleteddeleteddelete", Status: workspace.StatusDeleted}}, nil
		},
		rows: func(_ context.Context, project string) []dashboard.ProjectWorkspaceRow {
			if project != "shyntr" {
				return nil
			}
			return []dashboard.ProjectWorkspaceRow{{Name: "main", ID: cleanWS, State: string(status), Agents: agents}}
		},
		work: wk,
	}
	return w, wk
}

func TestTheFactsOfAProjectNameWhatStandsAgainstAndChangeWithANewRun(t *testing.T) {
	agents := []dashboard.ProjectAgentRow{{Name: "hopper", Directory: "/work/hopper", LastRun: time.Unix(1000, 0)}}
	w, _ := cleanRig(workspace.StatusStopped, agents)
	f, err := w.facts(context.Background(), cleanup.KindProject, "shyntr")
	if err != nil || !f.Exists || len(f.Goes) == 0 || len(f.Stays) == 0 || len(f.Against) != 1 || !strings.Contains(f.Against[0], "workspace still exists (main)") || f.Print == "" {
		t.Fatalf("%v %+v", err, f)
	}
	again, _ := w.facts(context.Background(), cleanup.KindProject, "shyntr")
	if again.Print != f.Print {
		t.Error("the same thing has another print")
	}
	agents[0].LastRun = time.Unix(2000, 0) // a new run
	if ch, _ := w.facts(context.Background(), cleanup.KindProject, "shyntr"); ch.Print == f.Print {
		t.Error("a new run did not change the print")
	}
	if none, _ := w.facts(context.Background(), cleanup.KindProject, "other"); none.Exists {
		t.Error("a project that is not there exists")
	}
	w.rows = func(context.Context, string) []dashboard.ProjectWorkspaceRow { return nil }
	if free, _ := w.facts(context.Background(), cleanup.KindProject, "shyntr"); len(free.Against) != 0 {
		t.Errorf("no workspace, and something stands against it: %v", free.Against)
	}
}

func TestTheFactsOfAnAgentReadItsWorkAndFallWithANewCommit(t *testing.T) {
	agents := []dashboard.ProjectAgentRow{{Name: "hopper", Directory: "/work/hopper", Running: true}}
	w, wk := cleanRig(workspace.StatusRunning, agents)
	wk.liveOK = true
	wk.live = workstate.Work{Repo: workstate.RepoOK, Head: strings.Repeat("a", 40), Files: workstate.Files{Known: true, Count: 2}, Commits: workstate.Commits{Known: true, Count: 3}, Pub: workstate.PubNever}
	f, err := w.facts(context.Background(), cleanup.KindAgent, cleanWS+"/hopper")
	if err != nil || !f.Exists {
		t.Fatalf("%v %+v", err, f)
	}
	joined := strings.Join(f.Against, "|")
	for _, want := range []string{"the agent is working now", "2 files are not committed", "3 commits are nowhere else"} {
		if !strings.Contains(joined, want) {
			t.Errorf("against lacks %q: %v", want, f.Against)
		}
	}
	if len(wk.asked) != 1 || wk.asked[0] != "live /work/hopper" {
		t.Errorf("the work was read as %v", wk.asked)
	}
	wk.live.Head = strings.Repeat("b", 40) // a new commit
	if ch, _ := w.facts(context.Background(), cleanup.KindAgent, cleanWS+"/hopper"); ch.Print == f.Print {
		t.Error("a new commit did not change the print")
	}
	if none, _ := w.facts(context.Background(), cleanup.KindAgent, cleanWS+"/nobody"); none.Exists {
		t.Error("an agent that is not there exists")
	}
	if none, _ := w.facts(context.Background(), cleanup.KindWorkspace, "ws_deleteddeleteddeleteddelete"); none.Exists {
		t.Error("a tombstone is a workspace")
	}
	if bad, _ := w.facts(context.Background(), cleanup.KindWorkspace, cleanWS+"/hopper"); bad.Exists {
		t.Error("a workspace with an agent's shape")
	}
}

func TestASleepingWorkspaceSaysItsCopyIsNotKnownAndReadsTheStoppedRecord(t *testing.T) {
	agents := []dashboard.ProjectAgentRow{{Name: "hopper", Directory: "/work/hopper"}}
	w, wk := cleanRig(workspace.StatusStopped, agents)
	f, _ := w.facts(context.Background(), cleanup.KindWorkspace, cleanWS)
	if !f.Exists || len(wk.asked) != 1 || wk.asked[0] != "stopped /work/hopper" || !strings.Contains(strings.Join(f.Against, "|"), "not known while it sleeps") {
		t.Errorf("%+v %v", f, wk.asked)
	}
	wk.stopOK, wk.stopped = true, workstate.Work{Files: workstate.Files{Known: true, Count: 1}, Commits: workstate.Commits{Known: true, Count: 1}, Pub: workstate.PubUnknown}
	f, _ = w.facts(context.Background(), cleanup.KindWorkspace, cleanWS)
	if j := strings.Join(f.Against, "|"); !strings.Contains(j, "1 file is not committed") || !strings.Contains(j, "whether they are on GitHub is not known") || strings.Contains(j, "nowhere else") {
		t.Errorf("an unknown publication is said as nowhere else: %v", f.Against)
	}
	w.work = nil
	if f, _ = w.facts(context.Background(), cleanup.KindWorkspace, cleanWS); !f.Exists {
		t.Error("a Bridge that cannot read the work cannot say the thing exists")
	}
}

type cleanWS2 struct {
	status int
	body   string
	got    []string
}

func (c *cleanWS2) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	c.got = append(c.got, r.Method+" "+r.URL.Path+" "+r.Header.Get("X-Cirak-Operator")+" "+r.Header.Get("Content-Type")+" "+string(b))
	w.WriteHeader(c.status)
	_, _ = w.Write([]byte(c.body))
}

func TestTheYesRunsTheWorkspacesOwnHandlerAndTheRemoversOwnRemoval(t *testing.T) {
	h := &cleanWS2{status: 200, body: `{}`}
	rm := &cleanRemover{}
	w := &cleanupWorld{ws: h, remover: rm}
	if word, err := w.exec(context.Background(), cleanup.KindWorkspace, cleanWS, "nevzatcirak"); word != "" || err != nil {
		t.Errorf("%q %v", word, err)
	}
	if word, err := w.exec(context.Background(), cleanup.KindAgent, cleanWS+"/hopper", "nevzatcirak"); word != "" || err != nil {
		t.Errorf("%q %v", word, err)
	}
	if len(h.got) != 2 || h.got[0] != `POST /workspaces/`+cleanWS+`/remove nevzatcirak application/json {"confirm":"`+cleanWS+`"}` ||
		h.got[1] != `POST /workspaces/`+cleanWS+`/agents/hopper/archive nevzatcirak application/json {"confirm":"hopper"}` {
		t.Errorf("the handler was asked %q", h.got)
	}
	if word, err := w.exec(context.Background(), cleanup.KindProject, "shyntr", "nevzatcirak"); word != "" || err != nil || len(rm.names) != 1 || rm.names[0] != "shyntr" {
		t.Errorf("%q %v %v", word, err, rm.names)
	}
}

func TestARefusalOfTheRemovalIsItsClosedWordAndNothingElse(t *testing.T) {
	h := &cleanWS2{status: 409, body: `{"error_code":"CONFLICT","reason":"workspace_in_use","detail":"SECRET /home/x"}`}
	rm := &cleanRemover{err: &projects.Error{Code: "CONFLICT", Reason: projects.ReasonWorkspacesExist, Message: "SECRET"}}
	w := &cleanupWorld{ws: h, remover: rm}
	if word, _ := w.exec(context.Background(), cleanup.KindWorkspace, cleanWS, "op"); word != "workspace_in_use" {
		t.Errorf("%q", word)
	}
	if word, _ := w.exec(context.Background(), cleanup.KindProject, "shyntr", "op"); word != projects.ReasonWorkspacesExist {
		t.Errorf("%q", word)
	}
	h.body = `{"reason":"Not A Word /etc"}`
	if word, _ := w.exec(context.Background(), cleanup.KindWorkspace, cleanWS, "op"); word != "cleanup_failed" {
		t.Errorf("an open word: %q", word)
	}
	rm.err = &projects.Error{Code: "INTERNAL", Reason: "Not A Word /home/x", Message: "SECRET"}
	if word, _ := w.exec(context.Background(), cleanup.KindProject, "shyntr", "op"); word != "cleanup_failed" {
		t.Errorf("an error text: %q", word)
	}
	off := &cleanupWorld{}
	if word, _ := off.exec(context.Background(), cleanup.KindWorkspace, cleanWS, "op"); word != "cleanup_disabled" {
		t.Errorf("no workspaces service: %q", word)
	}
	if word, _ := off.exec(context.Background(), cleanup.KindProject, "shyntr", "op"); word != "remove_disabled" {
		t.Errorf("no remover: %q", word)
	}
}

func TestOnlyAProcessThatWritesTheRegistryHasTheService(t *testing.T) {
	var none *projectsWiring
	none.wireCleanup(func(string) string { return "" }, nil, nil, false) // must not panic
	pw := &projectsWiring{cfg: &projects.Config{RegistryDir: t.TempDir()}}
	pw.wireCleanup(func(string) string { return "" }, nil, nil, false)
	if pw.cleanup != nil {
		t.Error("a wiring with no registry has the service")
	}
}

func TestTheCardsReadTheFactsAfreshAndDropWhatFell(t *testing.T) {
	agents := []dashboard.ProjectAgentRow{{Name: "hopper", Directory: "/work/hopper", LastRun: time.Unix(1000, 0)}}
	w, _ := cleanRig(workspace.StatusStopped, agents)
	svc := &cleanup.Service{Dir: t.TempDir(), Facts: w.facts, Exec: w.exec}
	res, e := svc.Request(context.Background(), "chat-1", cleanup.KindProject, "shyntr", "<b>done</b>", "key-clean-0001")
	if e != nil {
		t.Fatal(e)
	}
	got := cleanupAsks(context.Background(), svc)
	if len(got) != 1 || got[0].Request != res.Record.ID || got[0].Reason != "<b>done</b>" || len(got[0].Against) != 1 || got[0].State != "pending" {
		t.Fatalf("%+v", got)
	}
	agents[0].LastRun = time.Unix(2000, 0) // a new run since the request
	if got = cleanupAsks(context.Background(), svc); len(got) != 0 {
		t.Errorf("a request that fell is still asked about: %+v", got)
	}
	if cleanupAsks(context.Background(), nil) != nil {
		t.Error("no service, some cards")
	}
}

// A's P3-1 of #2964: a project removed and registered again under the same name (another remote, or at another time) is not the thing the request was made about, though its workspaces are the same.
func TestTheFactsOfAProjectRegisteredAgainAreAnotherPrint(t *testing.T) {
	w, _ := cleanRig(workspace.StatusStopped, nil)
	first, _ := w.facts(context.Background(), cleanup.KindProject, "shyntr")
	for name, ident := range map[string]string{"another remote": "other/shyntr|2026-12-01T00:00:00Z", "another time": "acme/shyntr|2026-12-24T00:00:00Z"} {
		w.project = func(n string) (string, bool) { return ident, n == "shyntr" }
		if again, _ := w.facts(context.Background(), cleanup.KindProject, "shyntr"); again.Print == first.Print {
			t.Errorf("%s: the print is the same", name)
		}
	}
}
