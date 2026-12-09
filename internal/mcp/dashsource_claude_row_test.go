package mcp

import (
	"context"
	"testing"

	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// DASH-CLAUDE-DETAIL (#999): the Claude rows of the console list and detail carry the directory, the native title and the live
// state from the same source list_sessions uses, instead of an empty "pending" row.
func TestDashboardSourceClaudeRowsCarryDirectoryTitleAndState(t *testing.T) {
	s, _ := newDashServer(t, []string{claudeGlobal}, nil)
	s.Claude = newFakeClaude()
	got, err := s.DashboardSource(nil).Sessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var row *dashboard.Session
	for i := range got {
		if got[i].Harness == "claudecode" {
			row = &got[i]
		}
	}
	if row == nil || row.ID != claudeUUID || row.Root != "/srv/proj" || row.Title != "demo" || row.State != "idle" {
		t.Fatalf("claude row: %+v", row)
	}
	det, err := s.DashboardSource(nil).SessionDetail(context.Background(), "claudecode", claudeUUID)
	if err != nil || det.Root != "/srv/proj" || det.Title != "demo" || det.State != "idle" {
		t.Fatalf("claude detail: %+v %v", det, err)
	}
}
