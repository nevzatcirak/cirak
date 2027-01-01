package dashboard

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// FIX-2766 (task #2804, A's review #2789 of PR #2766).

func listedKindi() []Session {
	return []Session{fit2Session("11111111-1111-4111-8111-111111111111", kindiRoot(), v2Now)}
}

// P2-1: a run that is still going, with nothing in it yet, did not "leave" anything: the page says it has just started.
func TestARunThatHasJustStartedIsNotARunThatLeftNothing(t *testing.T) {
	for _, l := range []struct{ tag, want, bad string }{
		{"en", "Its run has just started", "left nothing"},
		{"tr", "Çalışması yeni başladı", "bırakmadı"},
	} {
		m := fit3Model()
		src := &trSource{fakeSource: &fakeSource{rows: listedKindi()}, model: TranscriptModel{State: TranscriptOK, Runs: []TranscriptRun{{Started: v2Now.Add(-time.Minute)}}}}
		var b string
		if l.tag == "tr" {
			b = turkishGet(t, NewHandlerOptions(src, nil, Options{Projects: fakeProjectPages{m: m}, Now: func() time.Time { return v2Now }}), "/projects/login-keycloak/main/kindi")
		} else {
			b = whyPage(t, src)
		}
		if !strings.Contains(b, l.want) || strings.Contains(b, l.bad) || strings.Count(b, `class="label agent-quiet"`) != 1 {
			t.Errorf("%s: an open run with nothing yet: the page does not say it has just started", l.tag)
		}
	}
	// an ended run (or one with a state) that left nothing still says so
	ended := &trSource{fakeSource: &fakeSource{rows: listedKindi()}, model: TranscriptModel{State: TranscriptOK, Runs: []TranscriptRun{{Started: v2Now.Add(-time.Hour), State: "success"}}}}
	if b := whyPage(t, ended); !strings.Contains(b, "Its last run left nothing to show") {
		t.Error("a run with a state but no end time is not open")
	}
}

// P2-2: the page of a stopped workspace (Start only) has no button called "Stop the workspace", and the label is put only on a Stop.
func TestAStoppedWorkspacesAgentPageHasNoStopTheWorkspace(t *testing.T) {
	ws := &fakeWorkspaces{model: WorkspacesModel{ActionsOn: true, Rows: []WorkspaceRow{{ID: fit2WS, Name: "login-keycloak", Record: "stopped", Daemon: "stopped", DaemonKnown: true, SessionsKnown: true}}}}
	m := s4Agents()
	m.Rows[0].Workspaces[0].State = "stopped"
	body := fit2Get(t, NullSource{}, m, Options{Workspaces: ws}, "/projects/login-keycloak/main/kindi")
	if !strings.Contains(body, `data-act="start"`) {
		t.Fatal("the fixture has no Start: it no longer tests a stopped workspace")
	}
	if strings.Contains(body, "Stop the workspace") || strings.Contains(body, `data-act="stop"`) {
		t.Error("a stopped workspace's agent page has a Stop")
	}
	d := newDash(NullSource{}, Options{Workspaces: ws, Projects: fakeProjectPages{m: m}, Now: func() time.Time { return v2Now }})
	v, ok := d.agentPageOf(context.Background(), i18n.EN, m, "login-keycloak", "main", "kindi", "", -1)
	if !ok || v.Acts == nil || !v.Acts.Start || v.Acts.Stop {
		t.Fatalf("the view of a stopped workspace: %+v", v)
	}
	if v.Acts.Label != "" {
		t.Errorf("a workspace with no Stop carries the Stop's label %q", v.Acts.Label)
	}
}

// P3-1: "no session to show" is true also when the Bridge lists only an archived one.
func TestTheNoSessionSentenceIsTrueForAnArchivedOnlySession(t *testing.T) {
	archived := listedKindi()
	archived[0].Archived = true
	for name, src := range map[string]Source{
		"none listed":   &trSource{fakeSource: &fakeSource{}, model: fit2Model()},
		"archived only": &trSource{fakeSource: &fakeSource{rows: archived}, model: fit2Model()},
	} {
		b := whyPage(t, src)
		wantAll(t, name, b, "Kindi has no session to show in this workspace")
		wantNone(t, name, b, "lists no session")
	}
	b := turkishGet(t, NewHandlerOptions(&trSource{fakeSource: &fakeSource{rows: archived}, model: fit2Model()}, nil, Options{Projects: fakeProjectPages{m: fit3Model()}, Now: func() time.Time { return v2Now }}), "/projects/login-keycloak/main/kindi")
	wantAll(t, "the Turkish archived only", b, "Kindi için bu çalışma alanında gösterilecek bir oturum yok")
	wantNone(t, "the Turkish archived only", b, "listelemiyor")
}

// P3-2: an answer without steps, or only changed files, is work: no sentence of why. A running agent with no last run yet is not one that has done nothing: no sentence for Chat.
func TestAnAnswerOrChangedFilesAloneAreWorkAndARunningAgentIsNotNew(t *testing.T) {
	answer := TranscriptModel{State: TranscriptOK, Runs: []TranscriptRun{{Started: v2Now.Add(-time.Hour), Ended: v2Now, Items: []TranscriptItem{{Kind: ItemProse, Text: "Nothing needed a change."}}}}}
	files := TranscriptModel{State: TranscriptOK, Runs: []TranscriptRun{{Started: v2Now.Add(-time.Hour), Ended: v2Now}}, Changes: []FileChange{{Path: kindiRoot() + "/a.go", Edits: 1, Added: 2}}}
	for name, c := range map[string]struct {
		m    TranscriptModel
		want string
	}{"an answer alone": {answer, "Nothing needed a change."}, "changed files alone": {files, "<dd>1 file</dd>"}} {
		b := whyPage(t, &trSource{fakeSource: &fakeSource{rows: listedKindi()}, model: c.m})
		wantAll(t, name, b, c.want)
		wantNone(t, name, b, "agent-quiet", "left nothing")
	}
	m := fit3Model()
	a := &m.Rows[0].Workspaces[0].Agents[0]
	a.Running, a.LastRun = true, time.Time{}
	b := fit2Get(t, &trSource{fakeSource: &fakeSource{}, model: fit2Model()}, m, Options{}, "/projects/login-keycloak/main/kindi")
	wantNone(t, "a running agent with no last run", b, "ask Kindi to start on a first job", "Give it a job from Chat")
	wantAll(t, "a running agent with no last run", b, "has no session to show")
}
