package console

import (
	"strings"
	"testing"
)

// The ADR text names what is built, what is not and the questions, so the record cannot drift from the code.
func TestTheADRsNameTheCodeSurfaceAndWhatIsOpen(t *testing.T) {
	a31 := readDoc(t, "docs/adr/ADR-031-remote-operator-console.md")
	for _, want := range []string{"## 12. Amendment A1: code-server of one workspace through the gate", codeRouteTemplate, "`CodeTargets.Resolve(id)`", "No request value names a socket", "never on a published port", "ALLOW-list", "Service-Worker-Allowed", "frame-ancestors 'self'", "no `Set-Cookie` header; a script can still set cookies", "precondition", "open risk",
		"the record is asked", "BuildWorkspace(admittedIDs, id)", "exactly one `Origin`"} {
		if !strings.Contains(a31, want) {
			t.Errorf("ADR-031 lacks %q", want)
		}
	}
	a38 := readDoc(t, "docs/adr/ADR-038-A1-deployment-and-toolchain.md")
	for _, want := range []string{"## As built: CS1", "`ListenForwarderAs(dir, name, ...)`", "`code.sock`", "`CodeServerCommand()`", "`--auth none`", "One origin for all workspaces", "allow-list", "Review fixes of #1430", "**Not built:**", "UNVERIFIED", "`provider_not_built`"} {
		if !strings.Contains(a38, want) {
			t.Errorf("ADR-038 A1 lacks %q", want)
		}
	}
}
