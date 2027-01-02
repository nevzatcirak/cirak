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

// OPENCODE-LIVE (#3089, D249, D250), part 2: a row on the live map for each OpenCode session whose run Cirak started, now or last. Every fixture is fabricated.

type ocLive struct{ b *steps.Board }

func (o ocLive) SessionLive(id string) (steps.Snapshot, bool) {
	k := steps.OpenCodeKey(id)
	if k == "" {
		return steps.Snapshot{}, false
	}
	return o.b.Snapshot(k)
}

// personSessions is a Source whose list of sessions is the person's own, as the real one is (ADR-044).
type personSessions struct {
	*fakeSource
	by map[string][]Session
}

func (p personSessions) Sessions(ctx context.Context) ([]Session, error) {
	who, _ := access.PersonFrom(ctx)
	return p.by[who], nil
}

type ocBody struct {
	Agents []struct {
		Project, Workspace, Agent, State, Tool, Model, Machine, Href, Face, Letter, Since string
		Waiting                                                                           bool
		Current                                                                           *struct{ Kind, Name string }
		Counts                                                                            map[string]int
		Steps                                                                             []struct {
			Kind, Name string
			Failed     bool
		}
		End *struct{ Kind string }
	} `json:"agents"`
}

func ocGet(t *testing.T, h http.Handler, person string) (ocBody, string) {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/api/state/live", nil)
	r.Header.Set(operatorHeader, person)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var b ocBody
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatalf("%v: %s", err, rec.Body)
	}
	return b, rec.Body.String()
}

func ocFixture(t *testing.T) (http.Handler, *steps.Board) {
	t.Helper()
	old := personOf
	t.Cleanup(func() { personOf = old })
	personOf = func(op string) string { return op }
	b := steps.NewBoard()
	t0 := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	a := steps.OpenCodeKey("ses_run")
	b.Begin(a, t0)
	b.SetOpenCodeModel(a, "gpt-5")
	b.Add(a, "c1", steps.Write, "cart.go", false, t0.Add(time.Second))
	b.Add(a, "c2", steps.Command, "", false, t0.Add(2*time.Second))
	b.Fail(a, "c2")
	w := steps.OpenCodeKey("ses_wait")
	b.Begin(w, t0)
	b.Add(w, "", steps.Read, "a.go", false, t0.Add(time.Second))
	d := steps.OpenCodeKey("ses_done")
	b.Begin(d, t0)
	b.Add(d, "", steps.Net, "", false, t0.Add(time.Second))
	b.Finish(d, steps.End{Kind: "finished"}, t0.Add(time.Minute))
	for _, id := range []string{"ses_archived", "ses_claude"} { // known to the board, but not rows
		b.Begin(steps.OpenCodeKey(id), t0)
	}
	rows := []Session{
		{Harness: "opencode", ID: "ses_run", Title: "Fix the\x1b[31m cart\n page", Root: "/srv/SECRET-clone/api", State: "running", LastActivity: t0.Add(time.Minute)},
		{Harness: "opencode", ID: "ses_wait", Title: "", Root: "/srv/SECRET-clone/api", State: "waiting_for_permission", LastActivity: t0.Add(2 * time.Minute)},
		{Harness: "opencode", ID: "ses_done", Title: strings.Repeat("long title ", 20), State: "idle", LastActivity: t0},
		{Harness: "opencode", ID: "ses_stranger", Title: "Not started by Cirak", State: "running"}, // the board never heard of it
		{Harness: "opencode", ID: "ses_archived", Title: "Archived", State: "idle", Archived: true},
		{Harness: "claudecode", ID: "ses_claude", Title: "A Claude session", State: "running"},
		{Harness: "opencode", ID: "ses/../bad", Title: "Bad id", State: "running"},
	}
	src := personSessions{&fakeSource{}, map[string][]Session{"alice": rows, "bob": {{Harness: "opencode", ID: "ses_bobs", Title: "Bob's", State: "running"}}}}
	b.Begin(steps.OpenCodeKey("ses_bobs"), t0)
	pr := stepsProjects{byPerson: map[string][]ProjectPageRow{"alice": {{Name: "api", Workspaces: []ProjectWorkspaceRow{{Name: "main", State: "running", ID: stepsWS1, Agents: []ProjectAgentRow{{Name: "hopper", Directory: "/work/hopper", Running: true}}}}}}}}
	ls := &stepsSource{board: steps.NewBoard()}
	return NewHandlerOptions(src, nil, Options{Projects: pr, Live: ls, LiveOpenCode: ocLive{b}, LiveMachine: "box-1"}), b
}

func TestAnOpenCodeSessionWithARunCirakStartedIsARowAndNoOtherIs(t *testing.T) {
	h, _ := ocFixture(t)
	b, raw := ocGet(t, h, "alice")
	if len(b.Agents) != 4 {
		t.Fatalf("%d rows: %s", len(b.Agents), raw)
	}
	by := map[string]int{}
	for i, a := range b.Agents {
		by[a.Href] = i
	}
	for _, gone := range []string{"/session/opencode/ses_stranger", "/session/opencode/ses_archived", "/session/claudecode/ses_claude", "/session/opencode/ses_bobs"} {
		if _, ok := by[gone]; ok {
			t.Errorf("%s is a row", gone)
		}
	}
	run := b.Agents[by["/session/opencode/ses_run"]]
	if run.Tool != "OpenCode" || run.Model != "gpt-5" || run.State != "working" || run.Waiting || run.Machine != "box-1" || run.Project != "api" || run.Workspace != "" {
		t.Errorf("run row %+v", run)
	}
	if !strings.HasPrefix(run.Face, "/faces/") || run.Letter != "" || strings.Contains(run.Agent, "cart") || strings.Contains(run.Agent, "Fix") || run.Agent == "" {
		t.Errorf("name %q face %q letter %q: a name of the desk's list and its face (ONE-AGENT, D267), never the title", run.Agent, run.Face, run.Letter)
	}
	if run.Current == nil || run.Current.Kind != "command" || run.Counts["write"] != 1 || run.Counts["command"] != 1 || len(run.Steps) != 3 || !run.Steps[0].Failed || run.Steps[1].Name != "cart.go" {
		t.Errorf("steps of the run row: %+v", run)
	}
	wait := b.Agents[by["/session/opencode/ses_wait"]]
	if wait.Agent == "OpenCode" || wait.Agent == "" || !strings.HasPrefix(wait.Face, "/faces/") || wait.State != "working" || !wait.Waiting || wait.Model != "" {
		t.Errorf("waiting row %+v", wait)
	}
	done := b.Agents[by["/session/opencode/ses_done"]]
	if done.State != "idle" || done.Current != nil || done.End == nil || done.End.Kind != "finished" || len([]rune(done.Agent)) > 80 || done.Counts["net"] != 1 {
		t.Errorf("finished row %+v", done)
	}
	// the Claude Code agent is still there, and the rows that work come first
	if by["/projects/api/main/hopper"] >= len(b.Agents) || b.Agents[0].State != "working" {
		t.Errorf("order or the Claude row: %+v", b.Agents)
	}
	// what is never shown
	for _, s := range []string{"SECRET", "/srv", "\x1b", "\\u001b", "\\n", "Not started", "Bob"} {
		if strings.Contains(raw, s) {
			t.Errorf("%q is in the answer: %s", s, raw)
		}
	}
	bob, _ := ocGet(t, h, "bob")
	if len(bob.Agents) != 1 || bob.Agents[0].Href != "/session/opencode/ses_bobs" || bob.Agents[0].Agent == "Bob's" || bob.Agents[0].Agent == "" {
		t.Errorf("bob's rows are his own: %+v", bob.Agents)
	}
}

func TestWithoutTheOpenCodeSourceThereIsNoOpenCodeRow(t *testing.T) {
	old := personOf
	t.Cleanup(func() { personOf = old })
	personOf = func(op string) string { return op }
	src := personSessions{&fakeSource{}, map[string][]Session{"alice": {{Harness: "opencode", ID: "ses_run", Title: "x", State: "running"}}}}
	h := NewHandlerOptions(src, nil, Options{Projects: stepsProjects{byPerson: map[string][]ProjectPageRow{}}, Live: &stepsSource{board: steps.NewBoard()}})
	if b, raw := ocGet(t, h, "alice"); len(b.Agents) != 0 {
		t.Fatalf("rows: %s", raw)
	}
}

// a source slow to answer: the page waits a short while, and its Claude Code rows are whole
type slowSessions struct {
	*fakeSource
	block chan struct{}
}

func (s slowSessions) Sessions(context.Context) ([]Session, error) { <-s.block; return nil, nil } // ignores its context, as a broken source may

func TestASlowOrBrokenSessionListNeverHoldsUpTheClaudeCodeRows(t *testing.T) {
	old, oldWait := personOf, liveSessionsWait
	t.Cleanup(func() { personOf, liveSessionsWait = old, oldWait })
	personOf = func(op string) string { return op }
	liveSessionsWait = 40 * time.Millisecond
	pr := stepsProjects{byPerson: map[string][]ProjectPageRow{"alice": {{Name: "api", Workspaces: []ProjectWorkspaceRow{{Name: "main", State: "running", ID: stepsWS1, Agents: []ProjectAgentRow{{Name: "hopper", Directory: "/work/hopper", Running: true}}}}}}}}
	s := slowSessions{&fakeSource{}, make(chan struct{})}
	t.Cleanup(func() { close(s.block) })
	h := NewHandlerOptions(s, nil, Options{Projects: pr, Live: &stepsSource{board: steps.NewBoard()}, LiveOpenCode: ocLive{steps.NewBoard()}})
	start := time.Now()
	b, raw := ocGet(t, h, "alice")
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("the page waited %v", d)
	}
	if len(b.Agents) != 1 || b.Agents[0].Agent != "hopper" || b.Agents[0].Tool != "claudecode" {
		t.Errorf("the Claude row is not whole: %s", raw)
	}
	// and a list that fails gives the same
	h2 := NewHandlerOptions(&fakeSource{rowsErr: context.DeadlineExceeded}, nil, Options{Projects: pr, Live: &stepsSource{board: steps.NewBoard()}, LiveOpenCode: ocLive{steps.NewBoard()}})
	if b, raw := ocGet(t, h2, "alice"); len(b.Agents) != 1 || b.Agents[0].Waiting {
		t.Errorf("a failed list: %s", raw)
	}
}

// the page script (at its size cap) shows any tool but "claudecode" as it is sent: the OpenCode row says "OpenCode" itself, and the script has no line for it
func TestTheOpenCodeRowSaysItsOwnToolWordAndTheScriptHasNoLineForIt(t *testing.T) {
	h, _ := ocFixture(t)
	b, raw := ocGet(t, h, "alice")
	seen := 0
	for _, a := range b.Agents {
		if strings.HasPrefix(a.Href, "/session/opencode/") {
			seen++
			if a.Tool != "OpenCode" {
				t.Errorf("tool %q: %s", a.Tool, raw)
			}
		} else if a.Tool != "claudecode" {
			t.Errorf("a Claude Code row's tool %q: %s", a.Tool, raw)
		}
	}
	if seen == 0 {
		t.Fatalf("no OpenCode row: %s", raw)
	}
	r := httptest.NewRequest(http.MethodGet, "/dashboard-live.js", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if strings.Contains(rec.Body.String(), "opencode") {
		t.Errorf("the script names opencode: it is at its cap and must not grow for a tool word")
	}
}

// the one rule of "waits for you" (waitsForAPerson, Home's and the Claude Code rows') marks an OpenCode row too: a permission and a question both, an archived session never (it has no row)
func TestAnOpenCodeRowWaitsByTheOneRuleOfWaitsForAPerson(t *testing.T) {
	old := personOf
	t.Cleanup(func() { personOf = old })
	personOf = func(op string) string { return op }
	b := steps.NewBoard()
	t0 := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	var rows []Session
	for _, st := range []string{"running", "waiting_for_permission", "waiting_for_input", "idle", "error", ""} {
		id := "ses_" + st
		if st == "" {
			id = "ses_blank"
		}
		b.Begin(steps.OpenCodeKey(id), t0)
		rows = append(rows, Session{Harness: "opencode", ID: id, Title: st, State: st, LastActivity: t0})
	}
	src := personSessions{&fakeSource{}, map[string][]Session{"alice": rows}}
	h := NewHandlerOptions(src, nil, Options{Projects: stepsProjects{byPerson: map[string][]ProjectPageRow{}}, Live: &stepsSource{board: steps.NewBoard()}, LiveOpenCode: ocLive{b}})
	got, raw := ocGet(t, h, "alice")
	if len(got.Agents) != len(rows) {
		t.Fatalf("%d rows: %s", len(got.Agents), raw)
	}
	for _, a := range got.Agents {
		var st string
		for _, r := range rows {
			if sessionHref(r.Harness, r.ID) == a.Href {
				st = r.State
			}
		}
		if a.Waiting != waitsForAPerson(st, false) {
			t.Errorf("state %q: waiting %v, the rule says %v", st, a.Waiting, waitsForAPerson(st, false))
		}
		if working := st == "running" || st == "waiting_for_permission"; (a.State == "working") != working {
			t.Errorf("state %q: drawn %q", st, a.State)
		}
	}
}

func TestTheSessionsOwnStateDecidesNowAndTheEndNotTheBoards(t *testing.T) {
	old := personOf
	t.Cleanup(func() { personOf = old })
	personOf = func(op string) string { return op }
	b := steps.NewBoard()
	t0 := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	stuck := steps.OpenCodeKey("ses_stuck") // the board still says it runs; the session says idle
	b.Begin(stuck, t0)
	b.Add(stuck, "", steps.Write, "a.go", false, t0.Add(time.Second))
	reborn := steps.OpenCodeKey("ses_reborn") // the board knows an end; the session works again
	b.Begin(reborn, t0)
	b.Add(reborn, "", steps.Read, "b.go", false, t0.Add(time.Second))
	b.Finish(reborn, steps.End{Kind: "finished"}, t0.Add(time.Minute))
	src := personSessions{&fakeSource{}, map[string][]Session{"alice": {
		{Harness: "opencode", ID: "ses_stuck", Title: "Stuck", State: "idle", LastActivity: t0},
		{Harness: "opencode", ID: "ses_reborn", Title: "Reborn", State: "running", LastActivity: t0},
	}}}
	h := NewHandlerOptions(src, nil, Options{Projects: stepsProjects{byPerson: map[string][]ProjectPageRow{}}, Live: &stepsSource{board: steps.NewBoard()}, LiveOpenCode: ocLive{b}})
	got, raw := ocGet(t, h, "alice")
	if len(got.Agents) != 2 {
		t.Fatalf("rows: %s", raw)
	}
	for _, a := range got.Agents {
		switch a.Agent {
		case "Stuck":
			if a.State != "idle" || a.Current != nil {
				t.Errorf("an idle session has a step now: %+v", a)
			}
		case "Reborn":
			if a.State != "working" || a.End != nil {
				t.Errorf("reborn: state %q end %+v: a working session has no end", a.State, a.End)
			}
		}
	}
}

type failingWithRows struct{ *fakeSource }

func (f failingWithRows) Sessions(context.Context) ([]Session, error) {
	return []Session{{Harness: "opencode", ID: "ses_run", Title: "Half read", State: "running"}}, context.DeadlineExceeded // a list that failed is no list, whatever it carries
}

func TestAFailedSessionListGivesNoRowsEvenWithRowsInIt(t *testing.T) {
	old := personOf
	t.Cleanup(func() { personOf = old })
	personOf = func(op string) string { return op }
	b := steps.NewBoard()
	b.Begin(steps.OpenCodeKey("ses_run"), time.Unix(1_700_000_000, 0))
	h := NewHandlerOptions(failingWithRows{&fakeSource{}}, nil, Options{Projects: stepsProjects{byPerson: map[string][]ProjectPageRow{}}, Live: &stepsSource{board: steps.NewBoard()}, LiveOpenCode: ocLive{b}})
	if got, raw := ocGet(t, h, "alice"); len(got.Agents) != 0 {
		t.Fatalf("rows from a failed list: %s", raw)
	}
}

func TestOpenCodeRowsNeedNoProjects(t *testing.T) {
	old := personOf
	t.Cleanup(func() { personOf = old })
	personOf = func(op string) string { return op }
	b := steps.NewBoard()
	b.Begin(steps.OpenCodeKey("ses_run"), time.Unix(1_700_000_000, 0))
	src := personSessions{&fakeSource{}, map[string][]Session{"alice": {{Harness: "opencode", ID: "ses_run", Title: "Alone", State: "running"}}}}
	h := NewHandlerOptions(src, nil, Options{LiveOpenCode: ocLive{b}})
	if got, raw := ocGet(t, h, "alice"); len(got.Agents) != 1 || got.Agents[0].Agent == "Alone" || got.Agents[0].Agent == "" {
		t.Fatalf("rows: %s", raw)
	}
}
