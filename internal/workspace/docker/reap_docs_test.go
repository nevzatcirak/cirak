package docker

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

// The ADR says what the code does: the query, the rule, the bound, and what the witness cannot do.
func TestADR038A7SaysWhatTheWitnessDoes(t *testing.T) {
	b, err := os.ReadFile("../../../docs/adr/ADR-038-A7-reap-witness-from-outside.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	for _, want := range []string{
		"GET /containers/cirak-ws-{id}/top?ps_args=" + topPsArgs,
		"at most **" + strconv.Itoa(reapAttempts) + "** looks " + strconv.Itoa(int(reapGap.Milliseconds())) + " ms apart",
		"above all what was reparented to the container's first process, is a leftover: not proven, guard held",
		"setsid", "double fork", "lookalike", "**64** execs", "`ownAddRun`", "service exec", "zombie", "`pids` limit", "not one atomic snapshot", "one second", "Seen live", "lone zombie", "`Zl`", "`NLWP`", "A stopped process is a leftover", "D116", "`RelayCap`", "not one atomic snapshot", "Exit and come back", "UNVERIFIED", "cgroup.procs", "DESIGN-QUESTION",
		"Changed by D122 (task #1902, ADR-038 A8 section 6a) for a WORK run only", "`left_processes`", "never signals it",
		"the daemon's best evidence", "same pid and same start time", "titles (`PID`, `PPID`, `STAT`, `NLWP`, `STARTED`)",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("ADR-038 A7 does not say %q", want)
		}
	}
	// review #1789 P2: the record must not promise what the daemon's two-step read cannot keep
	for _, not := range []string{"cannot hide from it", "is therefore never \"proven\"", "runs no code and only holds its pid, so it is left out of the decision (below).\n"} {
		if strings.Contains(doc, not) {
			t.Errorf("ADR-038 A7 still says %q", not)
		}
	}
}
