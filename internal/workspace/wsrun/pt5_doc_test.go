package wsrun

import (
	"os"
	"strings"
	"testing"
)

// The A5 record says what PT5 built, and the runbook tells the operator how to see an old wrapper.
func TestTheA5RecordAndTheRunbookSayWhatPT5Built(t *testing.T) {
	read := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	a5 := read("../../../docs/adr/ADR-038-A5-a-host-per-workspace.md")
	i := strings.Index(a5, "## As built: PT5, the wrapper's half (task #1812)")
	if i < 0 {
		t.Fatal("A5 has no As built: PT5 section")
	}
	sec := a5[i:]
	for _, want := range []string{"`RelayPorts`, `4096` and `8080`", "`portrule.AppText`", "`[::1]:<port>` (`RelayHost6`)", "`cirak-ws-run listening`", "at most 32",
		"`cirak-ws-run 2`", "PT5-DQ-1 (DESIGN-QUESTION)", "nothing of a D-item was changed", "`relayUpstream`, `upstream.go:45`"} {
		if !strings.Contains(sec, want) {
			t.Errorf("As built: PT5 does not say %s", want)
		}
	}
	rb := read("../../../docs/runbooks/ADR-038-A1-docker-live-check.md")
	j := strings.Index(rb, "### 3.3 A new wrapper needs a new parts volume (ADR-038 A5 PT5)")
	if j < 0 {
		t.Fatal("the runbook has no step 3.3")
	}
	step := rb[j:]
	step = step[:strings.Index(step, "\n## ")]
	for _, want := range []string{"/opt/cirak/bin/cirak-ws-run version", "/opt/cirak/bin/cirak-ws-run listening", "`cirak-ws-run 2`", "`cirak-ws-run 1`",
		"`cirak-ws-run: refused command line` and `exit=125`", "**nothing dialled**", "`apps_volume`", "`Start` reuses the container"} {
		if !strings.Contains(step, want) {
			t.Errorf("runbook 3.3 does not say %s", want)
		}
	}
	if VersionLine != "cirak-ws-run 2" || MaxListening != 32 || RelayHost6 != "::1" || RelayHost != "127.0.0.1" {
		t.Error("a value the record names changed: change A5 and the runbook with it")
	}
}
