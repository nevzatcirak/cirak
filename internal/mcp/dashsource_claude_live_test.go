package mcp

import (
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// Task #1099 item 2 (rc.7 live finding): Claude sessions run in a terminal (workers/a, workers/b) showed last activity "-". A Claude row took its last
// activity only from the Bridge's own history store, which holds the turns THIS Bridge ran; a session it never ran has no record there. The names-only
// resolution already carries the transcript's modification time (claudecode.Admitted.MTime, from an lstat; the transcript is never opened), so the row uses it.

func liveView() dashView {
	return dashView{bySession: map[string][]execution.Execution{}, guards: map[string]execution.GuardView{}}
}

func TestAClaudeRowOfASessionTheBridgeNeverRanUsesTheTranscriptModificationTime(t *testing.T) {
	d, _ := histSource(t, &histReader{hist: map[string]claudecode.ReadResult{}, calls: map[string]int{}})
	mt := time.Date(2026, 12, 10, 21, 0, 0, 0, time.UTC)
	sess := claudecode.Session{ID: claudeGlobal, Root: "/srv/proj", Admitted: &claudecode.Admitted{MTime: mt}}
	r := d.claudeRow(liveView(), sess)
	if !r.LastActivity.Equal(mt) {
		t.Fatalf("last activity %v, want the transcript's modification time %v", r.LastActivity, mt)
	}
	if r.Root != "/srv/proj" {
		t.Fatalf("root %q", r.Root)
	}
}

// Both signals are honest: the later one wins, so a turn the Bridge ran after the transcript was last listed is not hidden by an older mtime, and an older
// record never pulls a newer transcript back.
func TestAClaudeRowTakesTheLaterOfTheBridgeRecordAndTheTranscript(t *testing.T) {
	t0 := time.Date(2026, 12, 10, 20, 0, 0, 0, time.UTC)
	later := t0.Add(time.Hour)
	for name, tc := range map[string]struct{ rec, mtime, want time.Time }{
		"the transcript is newer": {t0, later, later},
		"the record is newer":     {later, t0, later},
	} {
		h := &histReader{hist: map[string]claudecode.ReadResult{claudeGlobal: {Records: []claudecode.Record{histTurnStart(1, "e1", "hello", tc.rec)}}}, calls: map[string]int{}}
		d, _ := histSource(t, h)
		r := d.claudeRow(liveView(), claudecode.Session{ID: claudeGlobal, Root: "/srv/proj", Admitted: &claudecode.Admitted{MTime: tc.mtime}})
		if !r.LastActivity.Equal(tc.want) {
			t.Errorf("%s: last activity %v, want %v", name, r.LastActivity, tc.want)
		}
	}
}

// Without an admitted chain (an explicit ACL entry) and without a record there is nothing to show, and the row says so rather than inventing a time.
func TestAClaudeRowWithNeitherSignalHasNoActivity(t *testing.T) {
	d, _ := histSource(t, &histReader{hist: map[string]claudecode.ReadResult{}, calls: map[string]int{}})
	if r := d.claudeRow(liveView(), claudecode.Session{ID: claudeGlobal, Root: "/srv/proj"}); !r.LastActivity.IsZero() {
		t.Fatalf("a time was invented: %v", r.LastActivity)
	}
	if r := d.claudeRow(liveView(), claudecode.Session{ID: claudeGlobal, Root: "/srv/proj", Admitted: &claudecode.Admitted{}}); !r.LastActivity.IsZero() {
		t.Fatalf("a zero modification time became an activity: %v", r.LastActivity)
	}
}
