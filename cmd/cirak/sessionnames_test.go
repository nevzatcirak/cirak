package main

import "testing"

// D270 (#3263): the record of the names of sessions is beside the history, in the workspace state directory; no absolute directory, no record.
func TestTheRecordOfSessionNamesIsInTheWorkspaceStateDirectory(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if got := sessionNamesFile(env(map[string]string{"CIRAK_WORKSPACE_STATE_DIR": "/var/lib/cirak/ws"})); got != "/var/lib/cirak/ws/session-names.json" {
		t.Errorf("got %q", got)
	}
	for _, d := range []string{"", "relative/dir"} {
		if got := sessionNamesFile(env(map[string]string{"CIRAK_WORKSPACE_STATE_DIR": d})); got != "" {
			t.Errorf("%q gave %q", d, got)
		}
	}
}
