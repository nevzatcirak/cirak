package dashboard

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// AGENT-PAGE item 1 (task #2720, D212): live, rc.28, an agent's page said "Idle. Last ran 16:19" and nothing below. Every way to a page without work says why, in one sentence; the page is
// never left empty. The agent is Kindi of the workspace main (running, ws_aaaa...), last run today; each case changes what the Bridge gives.

func whyPage(t *testing.T, src Source) string {
	t.Helper()
	return fit2Get(t, src, fit3Model(), Options{}, "/projects/login-keycloak/main/kindi")
}

func kindiRoot() string { return "/srv/state/" + fit2WS + "/work/kindi" }

func TestAnAgentPageWithoutWorkSaysWhy(t *testing.T) {
	listed := []Session{fit2Session("11111111-1111-4111-8111-111111111111", kindiRoot(), v2Now)}
	opencode := listed[0]
	opencode.Harness = "opencode"
	for name, c := range map[string]struct {
		src  Source
		want string
	}{
		"no reader of the work":    {&fakeSource{rows: listed}, "This Bridge does not give the console the agents&#39; work"},
		"the list cannot be read":  {&trSource{fakeSource: &fakeSource{rowsErr: errors.New("down")}, model: fit2Model()}, "The list of sessions could not be read just now"},
		"no session listed":        {&trSource{fakeSource: &fakeSource{}, model: fit2Model()}, "The Bridge lists no session of Kindi in this workspace"},
		"another harness":          {&trSource{fakeSource: &fakeSource{rows: []Session{opencode}}, model: fit2Model()}, "Kindi works with OpenCode here; the console shows the work of Claude Code sessions only."},
		"a history with no run":    {&trSource{fakeSource: &fakeSource{rows: listed}, model: TranscriptModel{State: TranscriptEmpty}}, "Its session holds no run yet."},
		"a model without runs":     {&trSource{fakeSource: &fakeSource{rows: listed}, model: TranscriptModel{State: TranscriptOK}}, "Its session holds no run yet."},
		"a terminal run":           {&trSource{fakeSource: &fakeSource{rows: listed}, model: TranscriptModel{State: TranscriptNotReadable, Reason: ReasonTerminalRun}}, "ran in a terminal"},
		"a terminal tail":          {&trSource{fakeSource: &fakeSource{rows: listed}, model: TranscriptModel{State: TranscriptTerminalTail}}, "ran in a terminal"},
		"an unreadable history":    {&trSource{fakeSource: &fakeSource{rows: listed}, model: TranscriptModel{State: TranscriptNotReadable, Reason: ReasonUnreadable}}, "Its history could not be read just now."},
		"a reader that fails":      {&trSource{fakeSource: &fakeSource{rows: listed}, err: errors.New("x")}, "Its history could not be read just now."},
		"a history begun mid-run":  {&trSource{fakeSource: &fakeSource{rows: listed}, model: TranscriptModel{State: TranscriptNotReadable, Reason: ReasonPartialHistory}}, "Its history starts in the middle of a run"},
		"a run that left nothing":  {&trSource{fakeSource: &fakeSource{rows: listed}, model: TranscriptModel{State: TranscriptOK, Runs: []TranscriptRun{{Started: v2Now.Add(-time.Hour), Ended: v2Now}}}}, "Its last run left nothing to show"},
		"an archived session only": {&trSource{fakeSource: &fakeSource{rows: []Session{func() Session { s := listed[0]; s.Archived = true; return s }()}}, model: fit2Model()}, "The Bridge lists no session of Kindi in this workspace"},
	} {
		b := whyPage(t, c.src)
		if !strings.Contains(b, c.want) {
			t.Errorf("%s: the page does not say %q", name, c.want)
		}
		if n := strings.Count(b, `class="label agent-quiet"`); n != 1 {
			t.Errorf("%s: %d sentences of why, want one", name, n)
		}
	}
}

func TestAWorkingAgentWhosePageHasWorkSaysNoWhy(t *testing.T) {
	b := whyPage(t, fit2Source(fit2Model()))
	if strings.Contains(b, `agent-quiet`) {
		t.Error("an agent with work says why it has none")
	}
}

func TestTheWhySentenceIsTurkishOnATurkishPage(t *testing.T) {
	m := fit3Model()
	b := turkishGet(t, NewHandlerOptions(&trSource{fakeSource: &fakeSource{}, model: fit2Model()}, nil, Options{Projects: fakeProjectPages{m: m}, Now: func() time.Time { return v2Now }}), "/projects/login-keycloak/main/kindi")
	if !strings.Contains(b, "Bridge bu çalışma alanında Kindi için bir oturum listelemiyor") {
		t.Error("the sentence of why is not Turkish")
	}
}

// A layout-0 workspace: its one agent works in /work itself, so its session's root ends in /<workspace>/work, without the agent's name.
func TestALayoutZeroAgentFindsItsSessionAndOtherwiseSaysWhy(t *testing.T) {
	m := fit3Model()
	m.Rows[0].Workspaces[0].Agents = []ProjectAgentRow{{Name: "kindi", Directory: "/work", Branch: "cirak/kindi", Running: true, LastRun: v2Now}}
	b := fit2Get(t, fit2Source(fit2Model(), fit2Session("11111111-1111-4111-8111-111111111111", "/srv/state/"+fit2WS+"/work", v2Now)), m, Options{}, "/projects/login-keycloak/main/kindi")
	wantAll(t, "a layout-0 agent", b, "What it said last", "Sign-in works.")
	wantNone(t, "a layout-0 agent", b, "agent-quiet")
	b = fit2Get(t, fit2Source(fit2Model(), fit2Session("11111111-1111-4111-8111-111111111111", "/srv/state/"+fit2WS+"/work/kindi", v2Now)), m, Options{}, "/projects/login-keycloak/main/kindi")
	wantAll(t, "a layout-0 agent whose session is elsewhere", b, "The Bridge lists no session of Kindi in this workspace")
}
