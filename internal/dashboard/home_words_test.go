package dashboard

import (
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

func wordModel(wsState string, idle int, agents ...ProjectAgentRow) ProjectPagesModel {
	r := projectRow("portal")
	for i := range agents {
		if agents[i].Directory == "" {
			agents[i].Directory = "/work/" + agents[i].Name
		}
	}
	r.Workspaces = []ProjectWorkspaceRow{{Name: "main", State: wsState, IdleStopMinutes: idle, Agents: agents}}
	return ProjectPagesModel{Rows: []ProjectPageRow{r}}
}

func stateOf(t *testing.T, l i18n.Lang, m ProjectPagesModel) homeRow {
	t.Helper()
	rows, _, _, _, _ := homeTable(l, m, hlNow, homeQuery{})
	if len(rows) != 1 {
		t.Fatalf("rows %+v", rows)
	}
	return rows[0]
}

// HOME-WORDS (#2884, D237 (2), Q3 to Q5 as the maintainer answered): the words of Home's list are Working, Waiting for you, Ready, Stopped (with its reason when the idle rule stopped the workspace) and
// Finished. The sleep of a workspace is not a word.
func TestHomesStateWordsAreWorkingWaitingReadyStoppedAndFinished(t *testing.T) {
	ran := hlNow.Add(-3 * time.Hour)
	ask := ProjectMergeAsk{Project: "portal", Request: strings.Repeat("a", 32), Workspace: "main", Agent: "kindi", Head: "abcdef1234", Org: "acme", Repo: "portal", PR: 7, Files: 2,
		State: "pending", Expires: hlNow.Add(time.Hour).UTC().Format(time.RFC3339), At: hlNow.UTC().Format(time.RFC3339)}
	expired := ask
	expired.Expires = hlNow.Add(-time.Hour).UTC().Format(time.RFC3339)
	decided := ask
	decided.State = "merged"
	for name, c := range map[string]struct {
		m    ProjectPagesModel
		want string
	}{
		"working":                                  {wordModel("running", 0, ProjectAgentRow{Name: "kindi", Running: true, LastRun: ran}), "Working"},
		"working and a request waits":              {withAsk(wordModel("running", 0, ProjectAgentRow{Name: "kindi", Running: true, LastRun: ran}), ask), "Waiting for you"},
		"a request waits, not running":             {withAsk(wordModel("running", 0, ProjectAgentRow{Name: "kindi", LastRun: ran}), ask), "Waiting for you"},
		"an open permission of its run":            {wordModel("running", 0, ProjectAgentRow{Name: "kindi", Running: true, Waiting: true}), "Waiting for you"},
		"an expired request does not":              {withAsk(wordModel("running", 0, ProjectAgentRow{Name: "kindi", LastRun: ran}), expired), "Finished"},
		"a decided request does not":               {withAsk(wordModel("running", 0, ProjectAgentRow{Name: "kindi", LastRun: ran}), decided), "Finished"},
		"another agent's request":                  {withAsk(wordModel("running", 0, ProjectAgentRow{Name: "popper", LastRun: ran}), ask), "Finished"},
		"never had a job":                          {wordModel("running", 0, ProjectAgentRow{Name: "kindi"}), "Ready"},
		"never had a job, workspace off":           {wordModel("stopped", 0, ProjectAgentRow{Name: "kindi"}), "Ready"},
		"has a first request only":                 {wordModel("running", 0, ProjectAgentRow{Name: "kindi", FirstRequest: "Fix it"}), "Finished"},
		"ran, workspace running":                   {wordModel("running", 0, ProjectAgentRow{Name: "kindi", LastRun: ran}), "Finished"},
		"ran, workspace stopped":                   {wordModel("stopped", 0, ProjectAgentRow{Name: "kindi", LastRun: ran}), "Stopped"},
		"ran, workspace dormant":                   {wordModel("dormant", 0, ProjectAgentRow{Name: "kindi", LastRun: ran}), "Stopped"},
		"stopped by the idle rule (hour)":          {wordModel("stopped", 60, ProjectAgentRow{Name: "kindi", LastRun: ran}), "Stopped (idle for an hour)"},
		"stopped by the idle rule (45)":            {wordModel("stopped", 45, ProjectAgentRow{Name: "kindi", LastRun: ran}), "Stopped (idle for 45 minutes)"},
		"the idle reason of a running one is none": {wordModel("running", 60, ProjectAgentRow{Name: "kindi", LastRun: ran}), "Finished"},
	} {
		if got := stateOf(t, i18n.EN, c.m).State; got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	// no word of the list is "Asleep" or "Idle"
	for _, w := range []string{"Asleep", "Idle"} {
		for _, ws := range []string{"running", "stopped", "dormant"} {
			if got := stateOf(t, i18n.EN, wordModel(ws, 0, ProjectAgentRow{Name: "kindi", LastRun: hlNow.Add(-time.Hour)})).State; got == w {
				t.Errorf("workspace %s: the word %q is gone", ws, w)
			}
		}
	}
}

func withAsk(m ProjectPagesModel, a ProjectMergeAsk) ProjectPagesModel {
	m.Merges = append(m.Merges, a)
	return m
}

func TestHomesStateWordsInTurkish(t *testing.T) {
	ran := hlNow.Add(-3 * time.Hour)
	for name, c := range map[string]struct {
		m    ProjectPagesModel
		want string
	}{
		"waiting":  {wordModel("running", 0, ProjectAgentRow{Name: "kindi", Running: true, Waiting: true}), "Sizi bekliyor"},
		"ready":    {wordModel("running", 0, ProjectAgentRow{Name: "kindi"}), "Hazır"},
		"finished": {wordModel("running", 0, ProjectAgentRow{Name: "kindi", LastRun: ran}), "Bitti"},
		"stopped":  {wordModel("stopped", 0, ProjectAgentRow{Name: "kindi", LastRun: ran}), "Durdu"},
		"idle":     {wordModel("stopped", 60, ProjectAgentRow{Name: "kindi", LastRun: ran}), "Durdu (bir saat boşta)"},
	} {
		if got := stateOf(t, i18n.TR, c.m).State; got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// the order is as before: what works (and what waits) first, then what is stopped, then the rest by the last change
func TestHomesRowsKeepTheirOrderWithTheNewWords(t *testing.T) {
	ran := hlNow.Add(-3 * time.Hour)
	m := wordModel("running", 0, ProjectAgentRow{Name: "a", LastRun: ran}, ProjectAgentRow{Name: "b", Running: true, LastRun: ran})
	r := projectRow("shop")
	r.Workspaces = []ProjectWorkspaceRow{{Name: "main", State: "stopped", Agents: []ProjectAgentRow{{Name: "c", Directory: "/work/c", LastRun: hlNow.Add(-time.Hour)}}}}
	m.Rows = append(m.Rows, r)
	rows, _, _, _, _ := homeTable(i18n.EN, m, hlNow, homeQuery{})
	var got []string
	for _, x := range rows {
		got = append(got, x.Name+":"+x.State)
	}
	if strings.Join(got, ",") != "B:Working,C:Stopped,A:Finished" {
		t.Errorf("order %v", got)
	}
}

// the job: the title when there is one, else the first request, else "No job yet"; a first request that is a path or the agent's own branch is no job; the row cuts it
func TestTheJobOfARowIsItsTitleElseItsFirstRequestElseNoJobYet(t *testing.T) {
	job := func(a ProjectAgentRow) homeRow { return stateOf(t, i18n.EN, wordModel("running", 0, a)) }
	if r := job(ProjectAgentRow{Name: "kindi", Title: "Fix the footer", FirstRequest: "Something else"}); r.Job != "Fix the footer" || r.NoJob {
		t.Errorf("title wins: %+v", r)
	}
	if r := job(ProjectAgentRow{Name: "kindi", FirstRequest: "Test the sign-in page"}); r.Job != "Test the sign-in page" || r.NoJob {
		t.Errorf("first request: %+v", r)
	}
	if r := job(ProjectAgentRow{Name: "kindi"}); r.Job != "No job yet" || !r.NoJob {
		t.Errorf("neither: %+v", r)
	}
	for _, bad := range []string{"/work/kindi", "cirak/kindi", "~/x"} {
		if r := job(ProjectAgentRow{Name: "kindi", Branch: "cirak/kindi", FirstRequest: bad}); r.Job != "No job yet" || !r.NoJob {
			t.Errorf("first request %q: %+v", bad, r)
		}
	}
	long := strings.Repeat("word ", 40)
	if r := job(ProjectAgentRow{Name: "kindi", FirstRequest: long}); len([]rune(r.Job)) > maxHomeJob+1 || !strings.HasSuffix(r.Job, "…") {
		t.Errorf("a long first request is cut: %q", r.Job)
	}
	// a title that is a branch falls to the first request
	if r := job(ProjectAgentRow{Name: "kindi", Branch: "cirak/kindi", Title: "cirak/kindi", FirstRequest: "Fix it"}); r.Job != "Fix it" {
		t.Errorf("branch title: %+v", r)
	}
}

// the page escapes the first request wherever it shows (the wide table and the phone's rows)
func TestAFirstRequestWithMarkupIsEscapedOnHome(t *testing.T) {
	a := ProjectAgentRow{Name: "kindi", Directory: "/work/kindi", FirstRequest: `<script>alert(1)</script> & "x"`}
	b := hlHandler(wordModel("running", 0, a))
	if strings.Contains(b, "<script>alert(1)") || !strings.Contains(b, "&lt;script&gt;alert(1)") {
		t.Errorf("not escaped:\n%s", b)
	}
}

// a request waits on one agent of one workspace: the same name in another workspace of the project is not waiting
func TestARequestThatWaitsMarksOnlyTheAgentOfItsOwnWorkspace(t *testing.T) {
	ran := hlNow.Add(-3 * time.Hour)
	r := projectRow("portal")
	r.Workspaces = []ProjectWorkspaceRow{
		{Name: "main", State: "running", Agents: []ProjectAgentRow{{Name: "kindi", Directory: "/work/kindi", LastRun: ran}}},
		{Name: "second", State: "running", Agents: []ProjectAgentRow{{Name: "kindi", Directory: "/work/kindi", LastRun: ran}}},
	}
	m := withAsk(ProjectPagesModel{Rows: []ProjectPageRow{r}}, ProjectMergeAsk{Project: "portal", Request: strings.Repeat("b", 32), Workspace: "second", Agent: "kindi", Head: "abcdef1234", Org: "acme", Repo: "portal",
		PR: 3, Files: 1, State: "pending", Expires: hlNow.Add(time.Hour).UTC().Format(time.RFC3339), At: hlNow.UTC().Format(time.RFC3339)})
	rows, _, _, _, _ := homeTable(i18n.EN, m, hlNow, homeQuery{})
	got := map[string]string{}
	for _, x := range rows {
		got[x.Href] = x.State
	}
	if got["/projects/portal/main/kindi"] != "Finished" || got["/projects/portal/second/kindi"] != "Waiting for you" {
		t.Errorf("states %v", got)
	}
}

// the phone's rows speak the same words and the same job: an agent that never had a job is Ready, and the first request is its line when it has no title
func TestThePhonesRowsUseTheWordsAndTheFirstRequestToo(t *testing.T) {
	d := &dash{red: testRedactor()}
	ran := hlNow.Add(-72 * time.Hour)
	r := projectRow("portal")
	r.Workspaces = []ProjectWorkspaceRow{{Name: "main", State: "stopped", IdleStopMinutes: 60, Agents: []ProjectAgentRow{
		{Name: "kindi", Directory: "/work/kindi", LastRun: ran, FirstRequest: "Fix the footer"},
		{Name: "popper", Directory: "/work/popper"},
	}}}
	last, ready, _, _ := d.homeQuiet(i18n.EN, ProjectPagesModel{Rows: []ProjectPageRow{r}}, hlNow)
	if len(last) != 1 || last[0].Quiet != "Fix the footer" {
		t.Errorf("last %+v", last)
	}
	words := map[string]string{}
	for _, x := range ready {
		words[x.Name] = x.When
	}
	if words["Popper"] != "Ready" || len(words) != 1 { // Kindi is among those that finished last, so it is not listed twice
		t.Errorf("ready %+v", ready)
	}
}

// P3-3 of #3023: the first request that stands for what an agent did is cut at a word in characters (not bytes), with a mark; a Turkish line is not cut inside a letter or a word
func TestTheFirstRequestAsWhatAnAgentDidIsCutAtAWordInCharacters(t *testing.T) {
	d := &dash{red: testRedactor()}
	line := strings.Repeat("çalışma sayfasını düzelt ", 8) // 200 characters, many bytes of two
	got := d.agentDid(ProjectAgentRow{Name: "kindi", FirstRequest: line}, "")
	if n := len([]rune(got)); n > 81 || !strings.HasSuffix(got, "…") || strings.Contains(got, "\uFFFD") {
		t.Errorf("%d characters: %q", n, got)
	}
	if strings.HasSuffix(strings.TrimSuffix(got, "…"), "dü") || strings.HasSuffix(strings.TrimSuffix(got, "…"), "say") {
		t.Errorf("cut inside a word: %q", got)
	}
	if bidi := d.agentDid(ProjectAgentRow{Name: "kindi", FirstRequest: "fix \u202eoof"}, ""); strings.ContainsRune(bidi, '\u202e') {
		t.Errorf("format character kept: %q", bidi)
	}
}
