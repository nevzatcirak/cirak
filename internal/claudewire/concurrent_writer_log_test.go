package claudewire

import (
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// D93 item 1 (task #1497): the log line of a concurrent_writer decision names each tripping process, bounded.
func TestTheConcurrentWriterLogLineNamesEachTrippingProcess(t *testing.T) {
	hits := []claudecode.HolderHit{{PID: 7, Comm: "claude", Reason: claudecode.HolderReasonFamilyExe}, {PID: 9, Reason: claudecode.HolderReasonUnreadable}}
	if got, want := holdersText(hits), "pid 7 (claude, family_exe); pid 9 (unreadable)"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
	var many []claudecode.HolderHit
	for i := 1; i <= claudecode.MaxHolderPIDs+3; i++ {
		many = append(many, claudecode.HolderHit{PID: i, Comm: "node", Reason: claudecode.HolderReasonNodeClaude})
	}
	if got := holdersText(many); got[len(got)-len("and 3 more"):] != "and 3 more" {
		t.Errorf("unbounded: %q", got)
	}
}
