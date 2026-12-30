package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

const (
	asst2 = `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"I fixed the sign-out."},{"type":"tool_use","id":"t","name":"Bash","input":{}}]}}`
	asst3 = `{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"t","name":"Bash","input":{}}]}}`
)

func TestWhatAnAgentDidLastIsReadFromItsTranscript(t *testing.T) {
	claude := t.TempDir()
	writeTranscript(t, claude, "-work-kindi", "a.jsonl", promptA, asst, promptB, asst3, toolRes, asst2, asst3)
	got := lastWorkByAgent(claude, []string{"kindi"}, 2, map[string]bool{"kindi": true})["kindi"]
	if got.Asked != "second job" || got.Answer != "I fixed the sign-out." {
		t.Errorf("got %+v: want the newest prompt and the last words after it (a tool call is no words)", got)
	}
	if got := lastWorkByAgent(claude, []string{"kindi"}, 2, nil); len(got) != 0 {
		t.Errorf("an agent nobody asked for was read: %v", got)
	}
	if got := lastWorkByAgent(claude, []string{"kindi", "sinan"}, 2, map[string]bool{"sinan": true}); len(got) != 0 {
		t.Errorf("another agent's transcript was read: %v", got)
	}
}

func TestNothingIsReadBeyondTheTailOfAHostTranscript(t *testing.T) {
	claude := t.TempDir()
	pad := `{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"t","name":"Bash","input":{"x":"` + strings.Repeat("x", 1000) + `"}}]}}`
	lines := []string{promptA, asst2}
	for i := 0; i < 400; i++ {
		lines = append(lines, pad)
	}
	writeTranscript(t, claude, "-work-kindi", "a.jsonl", lines...)
	got := lastWorkByAgent(claude, []string{"kindi"}, 2, map[string]bool{"kindi": true})["kindi"]
	if got.Asked != "" || got.Answer != "" {
		t.Errorf("read beyond the tail: %+v", got)
	}
}

func TestOnlyAgentsOfAWorkspaceWithNoRunningContainerAreReadFromTheHost(t *testing.T) {
	for st, want := range map[workspace.Status]bool{workspace.StatusStopped: true, workspace.StatusDormant: true, workspace.StatusRunning: false, workspace.StatusCreating: false, workspace.StatusFailed: false, workspace.StatusDeleted: false} {
		if readsFromHost(st) != want {
			t.Errorf("%s: readsFromHost = %v, want %v", st, !want, want)
		}
	}
}

// The filler asks for the agents' last work exactly when the workspace's state says so, and puts it on the row.
func TestTheRowCarriesWhatAStoppedAgentDidLast(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	if _, _, _, err := r.e.workDirAgent(ctx, seedProject, "", ""); err != nil {
		t.Fatal(err)
	}
	r.e.branchOf = func(string, string) string { return "b" }
	r.e.lastRuns = func(string, []string, int) map[string]time.Time { return nil }
	asked := 0
	r.e.lastWork = func(string, []string, int, map[string]bool) map[string]lastWorkRow {
		asked++
		return map[string]lastWorkRow{"main": {Asked: "x", Answer: "y"}}
	}
	rows := r.e.projectWorkspaces(ctx, "api", func(workspace.ID, string) bool { return false })
	st := workspace.Status(rows[0].State)
	if readsFromHost(st) != (asked == 1) {
		t.Fatalf("state %s: read %d times", st, asked)
	}
	if got := rows[0].Agents[0].Last; readsFromHost(st) && (got == nil || got.Answer != "y") || !readsFromHost(st) && got != nil {
		t.Errorf("state %s: Last = %+v", st, got)
	}
}
