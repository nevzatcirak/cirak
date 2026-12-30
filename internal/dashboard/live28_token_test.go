package dashboard

import (
	"strings"
	"testing"
	"time"
)

// CONSOLE-LIVE-28 (task #2652) item 6: Settings says how long the token has left in plain words; the top bar keeps its chip.
func TestTheTokenRowOfSettingsSaysHowLongIsLeft(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		left time.Duration
		want string
	}{{27*24*time.Hour + time.Hour, "27 days left"}, {48 * time.Hour, "2 days left"}, {47 * time.Hour, "47 hours left"}, {time.Hour, "1 hour left"}, {52 * time.Minute, "52 minutes left"},
		{time.Minute, "1 minute left"}, {-time.Second, "Expired"}} {
		if got := expiryBadge(now, now.Add(c.left)).Left; got != c.want {
			t.Errorf("%v: %q, want %q", c.left, got, c.want)
		}
	}
	if b := expiryBadge(now, now.Add(27*24*time.Hour+time.Hour)); b.Text != "Token expires in 27 d 1 h" {
		t.Errorf("the top bar chip changed: %q", b.Text)
	}
}

// item 4: an agent's page writes a date the reader's own short way: today and yesterday in words, an older day as "Dec 28" (the reader's order), the year only when it is not this one.
func TestTheScriptWritesAShortDateInTheReadersZone(t *testing.T) {
	mk := func(iso string) map[string]any {
		return withID(node("main", nil, withID(withText(node("time", map[string]string{"datetime": iso, "data-loc": "dt"}), "x"), "dt")), "content")
	}
	for _, c := range []struct{ name, tz, now, at, want string }{
		{"today", "UTC", "2026-12-30T12:00:00Z", "2026-12-30T08:18:00Z", "today, 08:18"},
		{"yesterday", "UTC", "2026-12-30T12:00:00Z", "2026-12-29T08:18:00Z", "yesterday, 08:18"},
		{"older, this year", "UTC", "2026-12-30T12:00:00Z", "2026-12-28T10:50:00Z", "Dec 28, 10:50"},
		{"another year", "UTC", "2026-12-30T12:00:00Z", "2025-12-28T10:50:00Z", "Dec 28, 2025, 10:50"},
		{"the reader's midnight, not UTC's", "Europe/Istanbul", "2026-12-30T12:00:00Z", "2026-12-29T22:30:00Z", "today, 01:30"},
		{"just before the reader's midnight", "America/New_York", "2026-12-30T12:00:00Z", "2026-12-30T04:30:00Z", "yesterday, 23:30"},
	} {
		res := runJS(t, map[string]any{"dom": mk(c.at), "scripts": []string{scriptTime}, "tz": c.tz, "now": c.now, "steps": []any{map[string]any{"read": []string{"dt"}}}})
		if got := res.el(t, 0, "dt").Text; got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// item 5: an empty day says that only work through the Bridge is listed, and still loads the script that writes the day in the reader's zone.
func TestAnEmptyHistoryDaySaysWhatIsNotListedAndWritesTheDayInTheReadersZone(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	h := NewHandlerOptions(&fakeSource{}, nil, Options{Now: func() time.Time { return now }, History: &fakeHistory{}})
	b := fitGet(h, "/history?day=2026-12-29")
	for _, w := range []string{"Nothing ran on this day.", "Only work that went through the Bridge is listed here.", `<script src="/dashboard-time.js">`} {
		if !strings.Contains(b, w) {
			t.Errorf("the empty day lacks %q", w)
		}
	}
	if strings.Contains(b, "Everything since the Bridge started") && !strings.Contains(b, "overview") {
		t.Error("a heading with nothing under it")
	}
}

// item 8: on a desktop the first workspace's name has more room under the counts line; a phone keeps its gap.
func TestOnADesktopTheFirstWorkspaceStandsFurtherFromTheCounts(t *testing.T) {
	css := mustAsset(t, "assets/dashboard.css")
	if !strings.Contains(css, ".pj-sub + .ws { margin-top: 0; }") || !strings.Contains(mediaBlock(t, css, "(min-width: 60rem)"), ".pj-sub + .ws { margin-top: var(--space-4); }") {
		t.Error("the gap under the counts is not larger on a desktop")
	}
}

// item 5: executions that all ended long ago, no repository and no agent: nothing runs and nothing lies in the last day, so the fold at the foot of History has nothing under its heading.
func TestTheFootOfHistoryIsNotAHeadingOverOldExecutionsOnly(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	ended := now.Add(-5 * 24 * time.Hour)
	src := &fakeSource{execs: []Execution{{ID: "e1", State: "completed", Started: ended.Add(-time.Minute), Updated: ended, Ended: &ended}}}
	h := NewHandlerOptions(src, nil, Options{Now: func() time.Time { return now }, History: &fakeHistory{}})
	b := fitGet(h, "/history")
	if k := strings.Index(b, `<details class="rest"`); k >= 0 {
		t.Errorf("a heading with only old executions under it: %.700s", b[k:])
	}
}
