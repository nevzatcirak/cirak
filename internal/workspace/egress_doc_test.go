package workspace

import (
	"os"
	"strings"
	"testing"
)

// EGRESS-CLAUDE (task #1700, D106): the decision and the fixed list are written down, with the page they come from and the date it was read.
func TestTheEgressDecisionAndTheFixedHostListAreWrittenDown(t *testing.T) {
	adr, err := os.ReadFile("../../docs/adr/ADR-038-workspace-providers.md")
	if err != nil {
		t.Fatal(err)
	}
	run, err := os.ReadFile("../../docs/runbooks/ADR-038-W7-live-check.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"The proxy for every harness that calls a model", "`workspace.egress_proxy_image`", "https://code.claude.com/docs/en/network-config", "read 2026-12-24",
		"`api.anthropic.com`", "`platform.claude.com`", "CONNECT", "Teredo", "CheckEgressProxy", "never in an argument", "CIRAK_PROXY_ALLOW", "no file and no mount", "Two more residuals", "hairpin", "its **own** API key"} {
		if !strings.Contains(string(adr), want) {
			t.Errorf("the ADR lacks %q", want)
		}
	}
	for _, want := range []string{"### 2.1b The egress proxy image", "DQ-4 is decided", "decided by D106", "deploy/cirak-egress-proxy", "3.2 no longer waits for it", "refused: host", "CIRAK_PROXY_ALLOW", "delete and recreate Claude workspaces made before D106", "uses no\nfile"} {
		if !strings.Contains(string(run), want) {
			t.Errorf("the runbook lacks %q", want)
		}
	}
	if strings.Contains(string(run), "Waits for: #1528 and DQ-4") || strings.Contains(string(run), "BLOCKED (DQ-4") {
		t.Error("the runbook still says a step waits for DQ-4")
	}
}
