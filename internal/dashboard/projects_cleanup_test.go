package dashboard

import (
	"strings"
	"testing"
	"time"
)

func cleanAt(kind, target, state string) CleanupAsk {
	return CleanupAsk{Request: askID, Kind: kind, Target: target, Caller: "chat-1", Reason: `done with it <img src=x onerror=alert(1)>`, State: state,
		Goes: []string{"the agent's own copy"}, Stays: []string{"the branch on GitHub"}, Against: []string{"3 commits are nowhere else"}, Expires: v2Now.Add(time.Hour).Format(time.RFC3339)}
}

func TestHomeShowsARequestToCleanUpWithItsFactsAndTheReasonAsText(t *testing.T) {
	m := pubModel()
	m.Cleanups = []CleanupAsk{cleanAt("project", "api", "pending")}
	b := s4Home(t, &fakeSource{}, &m, Options{})
	for _, want := range []string{`data-cleanup="yes"`, `data-cleanup="no"`, `data-kind="project"`, `data-request="` + askID + `"`, "Chat asks to remove the project api", "Asked by Chat session chat-1",
		"done with it &lt;img src=x onerror=alert(1)&gt;", "What goes:", "the agent&#39;s own copy", "What stays:", "the branch on GitHub", "What stands against it now:", "3 commits are nowhere else",
		"Ends 2026-", `<script src="/dashboard-cleanup.js">`, "data-cleanup-result"} {
		if !strings.Contains(b, want) {
			t.Errorf("Home lacks %q", want)
		}
	}
	if strings.Contains(b, "<img src=x") {
		t.Error("the reason was not escaped")
	}
	if strings.Contains(b, "dashboard-merge.js") {
		t.Error("a clean-up request loads the merge script")
	}
}

func TestHomeDrawsNothingForACleanUpThatIsNotWaiting(t *testing.T) {
	m := pubModel()
	late := cleanAt("project", "api", "pending")
	late.Expires = v2Now.Add(-time.Second).Format(time.RFC3339)
	badID := cleanAt("project", "api", "pending")
	badID.Request = "zz"
	badKind := cleanAt("disk", "api", "pending")
	badTarget := cleanAt("project", "../x", "pending")
	badCaller := cleanAt("project", "api", "pending")
	badCaller.Caller = "<b>"
	m.Cleanups = []CleanupAsk{cleanAt("project", "api", "done"), cleanAt("project", "api", "declined"), cleanAt("project", "api", "changed"), late, badID, badKind, badTarget, badCaller}
	b := s4Home(t, &fakeSource{}, &m, Options{})
	for _, bad := range []string{"data-cleanup", "dashboard-cleanup.js", "Chat asks to remove"} {
		if strings.Contains(b, bad) {
			t.Errorf("Home draws %q", bad)
		}
	}
}

func TestACleanUpCardKeepsItsListsShortAndItsKindsApart(t *testing.T) {
	m := pubModel()
	a := cleanAt("agent", "main/hopper", "pending")
	for i := 0; i < 20; i++ {
		a.Goes = append(a.Goes, "line "+strings.Repeat("x", 400))
	}
	m.Cleanups = []CleanupAsk{a, cleanAt("workspace", "ws_abcdefghijklmnopqrstuvwxyz", "pending")}
	b := s4Home(t, &fakeSource{}, &m, Options{})
	if n := strings.Count(b, "line xxx"); n != maxCleanupLines-1 { // the first line of the list is another
		t.Errorf("%d long lines are shown, want %d", n, maxCleanupLines-1)
	}
	if strings.Contains(b, strings.Repeat("x", maxCleanupLine+1)) {
		t.Error("a line is not cut")
	}
	for _, want := range []string{"Chat asks to remove the agent main/hopper", "Chat asks to remove the workspace ws_abcdefghijklmnopqrstuvwxyz", `data-kind="agent"`, `data-kind="workspace"`} {
		if !strings.Contains(b, want) {
			t.Errorf("Home lacks %q", want)
		}
	}
}
