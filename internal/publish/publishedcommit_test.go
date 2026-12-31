package publish

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// WORK-STATE (task #2725): the commit the Bridge published, from the record alone, for the agent's own entry; a pending tip is not it, and a record that cannot be read is told apart from none.
func TestPublishedCommitIsTheRecordsCommitOfThatAgentAndNothingElse(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	pub, pend := strings.Repeat("a", 40), strings.Repeat("b", 40)
	if c, ok := PublishedCommitRead(dir, mProject, mWS, "main", "a1"); c != "" || !ok {
		t.Errorf("no record: %q %v", c, ok)
	}
	if err := saveRecord(dir, mProject, mWS, "main", "a1", func(e *entry) { e.Commit = pub }, now); err != nil {
		t.Fatal(err)
	}
	if err := saveRecord(dir, mProject, mWS, "main", "a2", func(e *entry) { e.Pending = pend }, now); err != nil {
		t.Fatal(err)
	}
	if c := PublishedCommit(dir, mProject, mWS, "main", "a1"); c != pub {
		t.Errorf("a1: %q", c)
	}
	if c := PublishedCommit(dir, mProject, mWS, "main", "a2"); c != "" {
		t.Errorf("a pending tip is the published commit: %q", c)
	}
	if c := PublishedCommit(dir, mProject, mWS, "main", "a3"); c != "" {
		t.Errorf("another agent: %q", c)
	}
	if err := os.WriteFile(filepath.Join(dir, mProject, recordFile), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, ok := PublishedCommitRead(dir, mProject, mWS, "main", "a1"); c != "" || ok {
		t.Errorf("an unreadable record: %q %v", c, ok)
	}
}
