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
		"setsid", "double fork", "lookalike", "**64** execs", "`ownAddRun`", "service exec", "zombie", "`pids` limit", "not one atomic snapshot", "one second", "Seen live", "Exit and come back", "UNVERIFIED", "cgroup.procs", "DESIGN-QUESTION",
		"never \"proven\"", "same pid and same start time", "titles (`PID`, `PPID`, `STAT`, `STARTED`)",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("ADR-038 A7 does not say %q", want)
		}
	}
}
