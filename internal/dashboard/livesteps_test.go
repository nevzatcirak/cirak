package dashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/access"
	"github.com/nevzatcirak/cirak/internal/steps"
)

// LIVE-1 (#3001, D245): one JSON address says, for each agent the viewer may see (the rule of Home, no other), what it does now and its last steps. Never a command, an address, a prompt, an output or a path.

type stepsProjects struct{ byPerson map[string][]ProjectPageRow }

func (s stepsProjects) ProjectPages(ctx context.Context) (ProjectPagesModel, error) {
	p, _ := access.PersonFrom(ctx)
	return ProjectPagesModel{Rows: s.byPerson[p]}, nil
}

type stepsSource struct {
	board *steps.Board
	asked []string
}

func (s *stepsSource) AgentLive(_ context.Context, ws, agent, session string) (steps.Snapshot, bool) {
	s.asked = append(s.asked, ws+"/"+agent+"/"+session)
	return s.board.Snapshot(steps.AgentKey(ws, agent))
}

const (
	stepsWS1 = "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"
	stepsWS2 = "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func stepsFixture(t *testing.T) (http.Handler, *stepsSource, *steps.Board) {
	t.Helper()
	old := personOf
	t.Cleanup(func() { personOf = old })
	personOf = func(op string) string { return op }
	b := steps.NewBoard()
	t0 := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	b.Begin(steps.AgentKey(stepsWS1, "hopper"), t0)
	b.SetModel(steps.AgentKey(stepsWS1, "hopper"), "claude-sonnet-4-5-20250929")
	b.Add(steps.AgentKey(stepsWS1, "hopper"), "t1", steps.Test, "", false, t0.Add(time.Second))
	b.Fail(steps.AgentKey(stepsWS1, "hopper"), "t1")
	b.Add(steps.AgentKey(stepsWS1, "hopper"), "", steps.Read, "main.go", false, t0.Add(2*time.Second))
	b.Begin(steps.AgentKey(stepsWS2, "popper"), t0)
	b.Add(steps.AgentKey(stepsWS2, "popper"), "", steps.Write, "SECRET-OF-BOB.go", false, t0.Add(time.Second))
	src := stepsProjects{byPerson: map[string][]ProjectPageRow{
		"alice": {{Name: "api", Workspaces: []ProjectWorkspaceRow{{Name: "main", State: "running", ID: stepsWS1, Agents: []ProjectAgentRow{
			{Name: "hopper", Directory: "/work/hopper", Running: true, ShortJob: "Login", ModelRanShort: "Haiku 1"},
			{Name: "kindi", Directory: "/work/kindi", LastRun: t0.Add(-time.Hour), ModelRanShort: "Opus 5.6"},
		}}}}},
		"bob": {{Name: "web", Workspaces: []ProjectWorkspaceRow{{Name: "fix-it", State: "running", ID: stepsWS2, Agents: []ProjectAgentRow{
			{Name: "popper", Directory: "/work/popper", Running: true, ModelRanShort: "Opus\n5.6"},
		}}}}},
	}}
	ls := &stepsSource{board: b}
	h := NewHandlerOptions(NullSource{}, nil, Options{Projects: src, Live: ls, LiveMachine: "box-1"})
	return h, ls, b
}

func stepsGet(h http.Handler, person, inm string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, "/api/state/live", nil)
	r.Header.Set(operatorHeader, person)
	if inm != "" {
		r.Header.Set("If-None-Match", inm)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

type stepsBody struct {
	Agents []struct {
		Project, Workspace, Agent, State, Tool, Model, Machine string
		ShortJob                                               string `json:"short_job"`
		Current                                                *struct{ Kind, Name string }
		Since                                                  string
		Counts                                                 map[string]int
		Steps                                                  []struct {
			Kind, Name, Thread string
			Failed             bool
		}
		End *struct{ Kind, Limit string }
	} `json:"agents"`
	More int
}

func decodeSteps(t *testing.T, rec *httptest.ResponseRecorder) stepsBody {
	t.Helper()
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var b stepsBody
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatalf("%v: %s", err, rec.Body)
	}
	return b
}

func TestTheLiveAddressSaysWhatEachAgentOfTheViewerDoesNow(t *testing.T) {
	h, ls, _ := stepsFixture(t)
	b := decodeSteps(t, stepsGet(h, "alice", ""))
	if len(b.Agents) != 2 {
		t.Fatalf("%d agents: %+v", len(b.Agents), b)
	}
	a := b.Agents[0]
	if a.Project != "api" || a.Workspace != "main" || a.Agent != "hopper" || a.State != "working" || a.ShortJob != "Login" || a.Tool != "claudecode" || a.Model != "Sonnet 4.5" || a.Machine != "box-1" {
		t.Errorf("agent %+v", a)
	}
	if a.Current == nil || a.Current.Kind != "read" || a.Current.Name != "main.go" || a.Since != "2026-12-31T10:00:02Z" {
		t.Errorf("now: %+v since %q", a.Current, a.Since)
	}
	if len(a.Steps) != 3 || a.Steps[0].Kind != "read" || a.Steps[1].Kind != "test" || !a.Steps[1].Failed || a.Steps[2].Kind != "message" {
		t.Errorf("steps %+v", a.Steps)
	}
	if a.Counts["test"] != 1 || a.Counts["read"] != 1 || a.Counts["write"] != 0 || len(a.Counts) != len(steps.Kinds) {
		t.Errorf("counts %v", a.Counts)
	}
	// an agent that does not work: no current step, the workspace's name is its job, the working one comes first // its model word is the record's (MODEL-PER-AGENT-2)
	k := b.Agents[1]
	if k.Agent != "kindi" || k.State != "idle" || k.Current != nil || k.ShortJob != "main" || k.Model != "Opus 5.6" {
		t.Errorf("idle agent %+v", k)
	}
	if len(ls.asked) == 0 {
		t.Error("the live source was never asked")
	}
}

func TestAnAgentOfSomebodyElseIsAbsentNotForbidden(t *testing.T) {
	h, _, _ := stepsFixture(t)
	alice := stepsGet(h, "alice", "")
	bob := stepsGet(h, "bob", "")
	if strings.Contains(alice.Body.String(), "popper") || strings.Contains(alice.Body.String(), "SECRET-OF-BOB") || strings.Contains(alice.Body.String(), "fix-it") {
		t.Errorf("alice sees bob's agent: %s", alice.Body)
	}
	if strings.Contains(bob.Body.String(), "hopper") || strings.Contains(bob.Body.String(), "kindi") {
		t.Errorf("bob sees alice's: %s", bob.Body)
	}
	if b := decodeSteps(t, bob); len(b.Agents) != 1 || b.Agents[0].Agent != "popper" {
		t.Errorf("bob %+v", b)
	}
	if none := stepsGet(h, "carol", ""); none.Code != 200 || strings.Contains(none.Body.String(), "hopper") || strings.Contains(none.Body.String(), "popper") {
		t.Errorf("a person with no agent: %d %s", none.Code, none.Body)
	}
	if alice.Header().Get("ETag") == bob.Header().Get("ETag") {
		t.Error("one person's answer has another's validator")
	}
}

func TestTheLiveAddressAnswers304WhenNothingChanged(t *testing.T) {
	h, _, b := stepsFixture(t)
	first := stepsGet(h, "alice", "")
	etag := first.Header().Get("ETag")
	if etag == "" {
		t.Fatal("no ETag")
	}
	if again := stepsGet(h, "alice", etag); again.Code != http.StatusNotModified || again.Body.Len() != 0 {
		t.Errorf("unchanged: %d %q", again.Code, again.Body)
	}
	time.Sleep(modelTTL + 50*time.Millisecond) // the view model is kept for a moment; a change shows after it
	b.Add(steps.AgentKey(stepsWS1, "hopper"), "", steps.Git, "", false, time.Date(2026, 12, 31, 10, 0, 9, 0, time.UTC))
	if changed := stepsGet(h, "alice", etag); changed.Code != 200 || changed.Header().Get("ETag") == etag {
		t.Errorf("changed: %d", changed.Code)
	}
}

func TestNothingOfARunsTextEverGoesOutOfTheLiveAddress(t *testing.T) {
	h, _, b := stepsFixture(t)
	// a file name is untrusted text: the Board kept a safe one, and the answer carries it as a string only
	b.Add(steps.AgentKey(stepsWS1, "hopper"), "", steps.Write, steps.SafeName("/srv/DIR-SECRET/ev\x1b[31mil\u202E.go"), false, time.Date(2026, 12, 31, 10, 0, 5, 0, time.UTC))
	body := stepsGet(h, "alice", "").Body.String()
	for _, bad := range []string{"DIR-SECRET", "\x1b", "\u202e", "/srv", "u001b", "u202e"} {
		if strings.Contains(body, bad) {
			t.Errorf("%q is in the answer: %s", bad, body)
		}
	}
	if !strings.Contains(body, `"ev[31mil.go"`) {
		t.Errorf("the safe name is not there: %s", body)
	}
}

func TestTheLiveAddressIsBoundedInAgentsAndBytes(t *testing.T) {
	old := personOf
	t.Cleanup(func() { personOf = old })
	personOf = func(op string) string { return op }
	b := steps.NewBoard()
	var ws []ProjectWorkspaceRow
	for i := 0; i < 8; i++ {
		var as []ProjectAgentRow
		for j := 0; j < 20; j++ {
			n := string(rune('a'+i)) + "agent" + string(rune('a'+j))
			as = append(as, ProjectAgentRow{Name: n, Directory: "/work/" + n, Running: true})
			k := steps.AgentKey(stepsWS1, n)
			b.Begin(k, time.Unix(0, 0).UTC())
			for s := 0; s < 60; s++ {
				b.Add(k, "", steps.Read, strings.Repeat("n", 79), false, time.Unix(int64(s), 0).UTC())
			}
		}
		ws = append(ws, ProjectWorkspaceRow{Name: "w" + string(rune('a'+i)), State: "running", ID: stepsWS1, Agents: as})
	}
	src := stepsProjects{byPerson: map[string][]ProjectPageRow{"alice": {{Name: "api", Workspaces: ws}}}}
	h := NewHandlerOptions(NullSource{}, nil, Options{Projects: src, Live: &stepsSource{board: b}})
	rec := stepsGet(h, "alice", "")
	if rec.Body.Len() > maxLiveBytes {
		t.Errorf("%d bytes, bound %d", rec.Body.Len(), maxLiveBytes)
	}
	got := decodeSteps(t, rec)
	if len(got.Agents) == 0 || len(got.Agents) > maxLiveAgents || got.More == 0 {
		t.Errorf("%d agents, more %d", len(got.Agents), got.More)
	}
}

func TestWithoutALiveSourceTheAddressListsTheAgentsAndNoSteps(t *testing.T) {
	old := personOf
	t.Cleanup(func() { personOf = old })
	personOf = func(op string) string { return op }
	src := stepsProjects{byPerson: map[string][]ProjectPageRow{"alice": {{Name: "api", Workspaces: []ProjectWorkspaceRow{{Name: "main", State: "running", ID: stepsWS1, Agents: []ProjectAgentRow{{Name: "hopper", Directory: "/work/hopper", Running: true}}}}}}}}
	h := NewHandlerOptions(NullSource{}, nil, Options{Projects: src})
	b := decodeSteps(t, stepsGet(h, "alice", ""))
	if len(b.Agents) != 1 || b.Agents[0].State != "working" || len(b.Agents[0].Steps) != 0 || b.Agents[0].Current != nil || b.Agents[0].Model != "" {
		t.Errorf("%+v", b)
	}
}

// The Bridge's own view of who works (the row) decides what is "now" and what is "last end": a Board that is behind the row never shows a current step on an agent that does not work, nor an end on one that does.
func TestTheRowDecidesWhatIsNowAndWhatIsTheLastEnd(t *testing.T) {
	old := personOf
	t.Cleanup(func() { personOf = old })
	personOf = func(op string) string { return op }
	b := steps.NewBoard()
	t0 := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	b.Begin(steps.AgentKey(stepsWS1, "late"), t0) // the Board says it works, the row says it does not
	b.Add(steps.AgentKey(stepsWS1, "late"), "", steps.Read, "x.go", false, t0)
	b.Begin(steps.AgentKey(stepsWS1, "early"), t0) // the row says it works, the Board says its last run ended
	b.Finish(steps.AgentKey(stepsWS1, "early"), steps.EndOf("completed", ""), t0)
	b.Begin(steps.AgentKey(stepsWS1, "done"), t0)
	b.Finish(steps.AgentKey(stepsWS1, "done"), steps.EndOf("failed", "limit_turns"), t0.Add(time.Minute))
	src := stepsProjects{byPerson: map[string][]ProjectPageRow{"alice": {{Name: "api", Workspaces: []ProjectWorkspaceRow{{Name: "main", State: "running", ID: stepsWS1, Agents: []ProjectAgentRow{
		{Name: "late", Directory: "/work/late"}, {Name: "early", Directory: "/work/early", Running: true}, {Name: "done", Directory: "/work/done", ShortJob: strings.Repeat("a", 19)},
	}}}}}}}
	h := NewHandlerOptions(NullSource{}, nil, Options{Projects: src, Live: &stepsSource{board: b}})
	got := decodeSteps(t, stepsGet(h, "alice", ""))
	by := map[string]int{}
	for i, a := range got.Agents {
		by[a.Agent] = i
	}
	late, early, done := got.Agents[by["late"]], got.Agents[by["early"]], got.Agents[by["done"]]
	if late.Current != nil || late.Since != "" || late.State != "idle" {
		t.Errorf("late %+v", late)
	}
	if early.End != nil || early.State != "working" {
		t.Errorf("early %+v", early)
	}
	if done.End == nil || done.End.Kind != "limit" || done.End.Limit != "turns" {
		t.Errorf("done %+v", done.End)
	}
	if done.ShortJob != "main" { // a job longer than 18 characters is not given out, never cut: the workspace's name stands
		t.Errorf("short job %q", done.ShortJob)
	}
	if got.Agents[0].Agent != "early" { // who works first
		t.Errorf("order %v", by)
	}
}

func TestTheAgentsPastTheBoundAreCountedNotListed(t *testing.T) {
	old := personOf
	t.Cleanup(func() { personOf = old })
	personOf = func(op string) string { return op }
	var ws []ProjectWorkspaceRow
	for i := 0; i < 4; i++ {
		var as []ProjectAgentRow
		for j := 0; j < 25; j++ {
			n := string(rune('a'+i)) + "agent" + string(rune('a'+j))
			as = append(as, ProjectAgentRow{Name: n, Directory: "/work/" + n})
		}
		ws = append(ws, ProjectWorkspaceRow{Name: "w" + string(rune('a'+i)), State: "running", ID: stepsWS1, Agents: as})
	}
	src := stepsProjects{byPerson: map[string][]ProjectPageRow{"alice": {{Name: "api", Workspaces: ws}}}}
	h := NewHandlerOptions(NullSource{}, nil, Options{Projects: src})
	got := decodeSteps(t, stepsGet(h, "alice", ""))
	if len(got.Agents) != maxLiveAgents || got.More != 100-maxLiveAgents {
		t.Errorf("%d agents listed, %d more", len(got.Agents), got.More)
	}
}

// MODEL-PER-AGENT-2 (#3017): a live row takes the model word of the run the Bridge follows; where no live view names one, the record's word for the agent's last run (never the asked one) stands in; a word that is
// not one line of letters, digits, dots and spaces is dropped.
func TestALiveRowShowsTheRecordsRanModelWhereNoLiveViewNamesOne(t *testing.T) {
	h, _, _ := stepsFixture(t)
	got := map[string]string{}
	for _, a := range decodeSteps(t, stepsGet(h, "alice", "")).Agents {
		got[a.Agent] = a.Model
	}
	if got["kindi"] != "Opus 5.6" {
		t.Errorf("kindi (no live view): %q", got["kindi"])
	}
	if got["hopper"] == "" || got["hopper"] == "Haiku 1" {
		t.Errorf("hopper (a live view names its model): %q", got["hopper"])
	}
	for _, a := range decodeSteps(t, stepsGet(h, "bob", "")).Agents {
		if a.Model != "" {
			t.Errorf("a word that is not one clean line reached the map: %q", a.Model)
		}
	}
}

// LIVE-3 (#3003 item 2): the answer says when the newest test failed (the tests station's red ring), and says nothing otherwise.
func TestTheLiveAddressSaysWhenTestsFailedAndHaveNotPassedSince(t *testing.T) {
	red := func(h http.Handler) map[string]bool {
		var body struct {
			Agents []struct {
				Agent       string
				TestsFailed *bool `json:"tests_failed"`
			} `json:"agents"`
		}
		rec := stepsGet(h, "alice", "")
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, a := range body.Agents {
			if a.TestsFailed != nil {
				if !*a.TestsFailed {
					t.Errorf("%s: tests_failed false is not sent, it is absent", a.Agent)
				}
				out[a.Agent] = true
			}
		}
		return out
	}
	h, _, _ := stepsFixture(t)
	if got := red(h); !got["hopper"] || got["kindi"] {
		t.Fatalf("hopper's newest test failed, kindi ran none: %v", got)
	}
	h, _, b := stepsFixture(t) // the answer is kept for a moment: a new fixture, where the tests ran again
	b.Add(steps.AgentKey(stepsWS1, "hopper"), "t2", steps.Test, "", false, time.Date(2026, 12, 31, 10, 0, 9, 0, time.UTC))
	if got := red(h); !got["hopper"] {
		t.Fatalf("LIVE-NITS (#3100 item 6): the tests run again and have not passed yet: still red: %v", got)
	}
	h, _, b = stepsFixture(t)
	b.Add(steps.AgentKey(stepsWS1, "hopper"), "t2", steps.Test, "", false, time.Date(2026, 12, 31, 10, 0, 9, 0, time.UTC))
	b.Pass(steps.AgentKey(stepsWS1, "hopper"), "t2")
	if got := red(h); got["hopper"] {
		t.Fatalf("the tests ran again and ended well: %v", got)
	}
}
