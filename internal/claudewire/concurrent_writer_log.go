package claudewire

import (
	"fmt"
	"log/slog"
	"strings"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// logConcurrentWriter writes the one line of a concurrent_writer decision (D93 item 1): the session, the execution and each tripping process as its
// pid, comm and closed reason. No path, command line or environ value is in it (the scan reads none of environ; the hit carries no path).
func logConcurrentWriter(session, executionID string, hits []claudecode.HolderHit) {
	slog.Warn("claude worker run interrupted: another process could write the session", "event", "concurrent_writer", "harness", "claudecode",
		"session_id", session, "execution_id", executionID, "holders", holdersText(hits))
}

// holdersText is "pid <n> (<comm>, <reason>)" for each hit, joined by "; ", at most claudecode.MaxHolderPIDs and then the count of the rest.
func holdersText(hits []claudecode.HolderHit) string {
	var parts []string
	for i, h := range hits {
		if i == claudecode.MaxHolderPIDs {
			parts = append(parts, fmt.Sprintf("and %d more", len(hits)-i))
			break
		}
		if h.Comm == "" {
			parts = append(parts, fmt.Sprintf("pid %d (%s)", h.PID, h.Reason))
			continue
		}
		parts = append(parts, fmt.Sprintf("pid %d (%s, %s)", h.PID, h.Comm, h.Reason))
	}
	return strings.Join(parts, "; ")
}
