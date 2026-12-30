package dashboard

import (
	"strings"
	"testing"
	"time"
)

// CONSOLE-LIVE-28 (task #2652) item 2: Home with nothing waiting.

func TestHomeWithNothingWaitingShowsTheLastFinishedAndTheAgentsThatAreThere(t *testing.T) {
	b := fitGet(quietHandler(), "/")
	for _, w := range []string{"Nothing needs your yes", `id="h-earlier" class="home-h">Last finished`, `<time class="hrow-when" datetime="2026-12-28T20:00:00Z" data-loc="dt">2026-12-28</time>`, `id="h-idle" class="home-h">Your agents`,
		"Idle, its workspace is stopped, no run yet", `<script src="/dashboard-time.js">`} {
		if !strings.Contains(b, w) {
			t.Errorf("Home lacks %q", w)
		}
	}
	if strings.Contains(b, "Finished today") || strings.Contains(b, "Working now") || strings.Contains(b, "No agent has worked yet") {
		t.Error("Home says what is not so")
	}
	// the latest first, at most three
	if i, j := strings.Index(b, "Kindi"), strings.Index(b, "Sinan"); i < 0 || j < 0 || strings.Count(b[strings.Index(b, `id="h-earlier"`):strings.Index(b, `id="h-idle"`)], `class="hrow"`) != 3 {
		t.Errorf("the earlier list is not the newest three")
	}
}

func TestHomeWithNoAgentAtAllSaysHowToStartFromChat(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	m := projectModel()
	m.Rows = []ProjectPageRow{projectRow("cirak")}
	h := NewHandlerOptions(&fakeSource{}, nil, Options{Now: func() time.Time { return now }, Projects: fakeProjectPages{m: m}})
	b := fitGet(h, "/")
	if !strings.Contains(b, `<p class="label home-none">No agent has worked yet. Start work from Chat:`) || strings.Contains(b, "Your agents") {
		t.Errorf("no sentence: %s", b)
	}
}

func TestHomeKeepsItsBusyShapeWhenSomethingWaits(t *testing.T) {
	b := fitGet(fitHandler(), "/") // the approved fixture: a request waits and Kindi works
	for _, gone := range []string{`id="h-earlier"`, `id="h-idle"`, "home-none"} {
		if strings.Contains(b, gone) {
			t.Errorf("a busy Home has %s", gone)
		}
	}
}
