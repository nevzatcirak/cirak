package dashboard

import (
	"context"
	"github.com/nevzatcirak/cirak/internal/i18n"
	"os"
	"strings"
	"testing"
	"time"
)

func TestHomeKeepsItsBusyShapeWhenSomethingWaits(t *testing.T) {
	b := fitGet(fitHandler(), "/") // the approved fixture: a request waits and Kindi works
	for _, gone := range []string{`id="h-last"`, `id="h-ready"`, "home-none"} {
		if strings.Contains(b, gone) {
			t.Errorf("a busy Home has %s", gone)
		}
	}
}

type countingOne struct {
	quietPages
	asked int
}

func (c *countingOne) ProjectPagesOf(ctx context.Context, name string) (ProjectPagesModel, error) {
	c.asked++
	return c.quietPages.ProjectPagesOf(ctx, name)
}

func homeOf(t *testing.T, p interface {
	ProjectPages(context.Context) (ProjectPagesModel, error)
}) string {
	t.Helper()
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	return fitGet(NewHandlerOptions(&fakeSource{}, nil, Options{Now: func() time.Time { return now }, Projects: p.(ProjectPagesSource)}), "/")
}

// HOME-ACCOUNT (task #2659) item 4: the page of an agent in a stopped workspace says Stopped and has the workspace's Start, by the same rule as the workspace page.
func TestAStoppedAgentsPageSaysStoppedAndHasStart(t *testing.T) {
	h := quietHandler()
	for _, p := range []string{"/projects/cirak/main/kindi", "/projects/cirak/second/hopper"} {
		b := fitGet(h, p)
		if !strings.Contains(b, `<p class="agent-state">Stopped`) || strings.Contains(b, `<p class="agent-state">Idle`) {
			t.Errorf("%s: the line does not say Stopped", p)
		}
		if !strings.Contains(b, ">Start<") || !strings.Contains(b, `data-act="start"`) {
			t.Errorf("%s: no Start button: %s", p, b[strings.Index(b, "agent-acts"):][:300])
		}
	}
	m, _ := stoppedModel()
	m.Rows[0].Workspaces = []ProjectWorkspaceRow{{Name: "main", State: "running", Agents: []ProjectAgentRow{{Name: "kindi", Directory: "/work/kindi", Branch: "x"}}}}
	if b := liveGet(t, m, "/projects/cirak/main/kindi"); !strings.Contains(b, `<p class="agent-state">Idle`) {
		t.Error("an agent of a running workspace that does not work must say Idle")
	}
}

func TestHomeStatusSaysWhenTheServerNeedsALook(t *testing.T) {
	d := &dash{dataNotice: func() []DataNotice { return []DataNotice{{Label: "Disk", Level: "warn", Text: "x"}} }, src: NullSource{}}
	if got := statusOf(d, 3); got != "Server needs a look: see Server health" {
		t.Errorf("status = %q", got)
	}
	// LANG-1b: the yellow square is the flag's, in every language (it used to read the English words)
	for _, l := range []i18n.Lang{i18n.EN, i18n.TR} {
		ctx := withLang(context.Background(), string(l))
		got, fine := d.homeStatus(ctx, 3)
		if fine || !(homeView{Status: got, StatusFine: fine}).StatusWarn() {
			t.Errorf("%s: %q is a warning but is not flagged one", l, got)
		}
	}
	d = &dash{dataNotice: func() []DataNotice { return nil }, src: NullSource{}}
	for n, want := range map[int]string{0: "Server fine", 1: "Server fine, 1 agent ready", 5: "Server fine, 5 agents ready"} {
		if got := statusOf(d, n); got != want {
			t.Errorf("%d agents: %q, want %q", n, got, want)
		}
		for _, l := range []i18n.Lang{i18n.EN, i18n.TR} {
			if got, fine := d.homeStatus(withLang(context.Background(), string(l)), n); !fine || (homeView{Status: got, StatusFine: fine}).StatusWarn() {
				t.Errorf("%s, %d agents: %q is the plain line but is flagged a warning", l, n, got)
			}
		}
	}
}

func TestADormantAgentIsStoppedToo(t *testing.T) {
	if b := liveGet(t, stoppedAgentModel("dormant", nil), "/projects/cirak/main/kindi"); !strings.Contains(b, `<p class="agent-state">Stopped`) {
		t.Error("an agent of a dormant workspace must say Stopped")
	}
}

// HOME-ACCOUNT addition (task #2683): the quiet Home beside the approved F-Home and F-Desktop.

func TestDayWordIsTodayYesterdayOrTheDate(t *testing.T) {
	now := time.Date(2026, 12, 30, 0, 5, 0, 0, time.UTC)
	for _, tc := range []struct {
		t    time.Time
		want string
	}{{now, "Today"}, {now.Add(-10 * time.Minute), "Yesterday"}, {now.Add(-24 * time.Hour), "Yesterday"}, {now.Add(-48 * time.Hour), "28 Dec"}, {time.Date(2026, 1, 3, 9, 0, 0, 0, time.UTC), "3 Jan"},
		{time.Date(2025, 12, 28, 9, 0, 0, 0, time.UTC), "28 Dec 2025"}} {
		if got := dayWord(i18n.EN, tc.t, now); got != tc.want {
			t.Errorf("dayWord(%v) = %q, want %q", tc.t, got, tc.want)
		}
	}
}

func TestWhatAnAgentDidIsItsLastFirstSentenceElseItsJob(t *testing.T) {
	for _, tc := range []struct {
		a    ProjectAgentRow
		want string
	}{
		{ProjectAgentRow{Last: &AgentLast{Answer: "\n## Done. I fixed the worker.\nSecond line"}, Title: "job"}, "Done."},
		{ProjectAgentRow{Last: &AgentLast{Answer: "Fixed the stuck worker, merged"}}, "Fixed the stuck worker, merged"},
		{ProjectAgentRow{Last: &AgentLast{Answer: "  \n "}, Title: "Test the sign-in"}, "Test the sign-in"},
		{ProjectAgentRow{Title: "Test the sign-in"}, "Test the sign-in"},
		{ProjectAgentRow{}, ""},
		{ProjectAgentRow{Last: &AgentLast{Answer: strings.Repeat("x", 200)}}, strings.Repeat("x", 80)},
	} {
		if got := (&dash{red: testRedactor()}).agentDid(tc.a, "p, main"); got != tc.want {
			t.Errorf("agentDid = %q, want %q", got, tc.want)
		}
	}
}

func TestTheTimeScriptHasTheDayOnlyMode(t *testing.T) {
	js, err := os.ReadFile("assets/dashboard-time.js")
	if err != nil || !strings.Contains(string(js), "'day'") || !strings.Contains(string(js), "x[0].toUpperCase()+x.slice(1)") {
		t.Error("dashboard-time.js has no day-only mode that capitalises Today and Yesterday")
	}
}

// LANG-2 / WAITS-FOR-YOU (task #2688, D205): the heading is "One thing waits for you", "Two things wait for you", ... and the approved pages carry no old words.
func TestTheHeadingSaysWaitsForYouForEveryCount(t *testing.T) {
	want := []string{"Nothing waits for you", "One thing waits for you", "Two things wait for you", "Three things wait for you", "Four things wait for you", "Five things wait for you", "Six things wait for you",
		"Seven things wait for you", "Eight things wait for you", "Nine things wait for you", "10 things wait for you", "25 things wait for you"}
	for n, w := range map[int]string{0: want[0], 1: want[1], 2: want[2], 3: want[3], 4: want[4], 5: want[5], 6: want[6], 7: want[7], 8: want[8], 9: want[9], 10: want[10], 25: want[11]} {
		if got := homeHeading(i18n.EN, n); got != w {
			t.Errorf("homeHeading(%d) = %q, want %q", n, got, w)
		}
	}
}

func TestNoApprovedPageNorLabelKeepsTheOldYesWords(t *testing.T) {
	for _, f := range []string{"Main", "A-Desktop", "C-Dark"} {
		b, err := os.ReadFile("../../docs/design/console-v4/" + f + ".html")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "your yes") || !strings.Contains(string(b), "Two things wait for you") {
			t.Errorf("%s still has the old words, or lost its heading", f)
		}
	}
	src, err := os.ReadFile("shell.go")
	if err != nil {
		t.Fatal(err)
	}
	// LANG-1b: the label is the catalogue's (home.needs.aria), whose English is the approved "What waits for you"
	if forms, _ := i18n.Raw(i18n.EN, "home.needs.aria"); strings.Contains(string(src), "needs your yes") || !strings.Contains(string(src), `aria-label="{{t .Lang "home.needs.aria"}}"`) || len(forms) != 1 || forms[0] != "What waits for you" {
		t.Error("the list's label for screen readers keeps the old words")
	}
}
