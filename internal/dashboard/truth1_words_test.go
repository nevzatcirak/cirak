package dashboard

import (
	"testing"
	"time"
)

// TRUTH-1 item 1 (#3176): a run whose end is not known (the Bridge's reads of the native server fail) shows "No answer since HH:MMZ" and not a running time nobody measured; a run that is read shows its time.
func TestARunWhoseEndIsNotKnownShowsWhereTheClockStoodAndNotARunningTime(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	started := now.Add(-42 * time.Minute)
	since := now.Add(-30 * time.Minute)
	rows, _ := execRows([]Execution{
		{ID: "a", State: "running", Started: started, Updated: now, Current: true, UnavailableSince: &since},
		{ID: "b", State: "running", Started: started, Updated: now},
	}, DefaultRedactor())
	clockRows(rows, now)
	if rows[0].Duration != "No answer since 11:30Z" {
		t.Errorf("a run with no answer: %q", rows[0].Duration)
	}
	if rows[1].Duration != "Running for 42 min 00 s" {
		t.Errorf("a run that is read: %q", rows[1].Duration)
	}
	// an ended one keeps its measured time whatever the window says
	end := started.Add(10 * time.Minute)
	rows, _ = execRows([]Execution{{ID: "c", State: "completed", Started: started, Ended: &end, UnavailableSince: &since}}, DefaultRedactor())
	clockRows(rows, now)
	if rows[0].Duration != "10 min 00 s" {
		t.Errorf("an ended run: %q", rows[0].Duration)
	}
}

// TRUTH-1 item 2: the screen says that the summary of a turn that changed the branch includes files that came with it.
func TestTheLabelOfATurnThatChangedTheBranchSaysSo(t *testing.T) {
	d := &dash{}
	with := d.messageView(MessageItem{Role: "user", DiffState: "changes", DiffBranch: true, Diffs: []DiffLine{{File: "a.go", Additions: 3, Deletions: 1}}}, "opencode", "ses_a", "msg_a")
	if want := "diff summary: includes files that came with a branch change, not only the agent's own work"; with.DiffLabel != want {
		t.Errorf("label %q", with.DiffLabel)
	}
	plain := d.messageView(MessageItem{Role: "user", DiffState: "changes", Diffs: []DiffLine{{File: "a.go", Additions: 3, Deletions: 1}}}, "opencode", "ses_a", "msg_a")
	if plain.DiffLabel != "diff summary" {
		t.Errorf("label %q", plain.DiffLabel)
	}
}
