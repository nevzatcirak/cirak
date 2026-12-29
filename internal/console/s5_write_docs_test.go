package console

import (
	"strings"
	"testing"
)

// ADR-033 S5: the amendment of ADR-031 and the as-built contract are part of the same PR (ADR-033 section 2). These tests keep the words that make the surface
// bounded: the two templates, the projects socket only, the CSRF rules, zero calls on a refusal, the same-UID residual recorded and not claimed as a control.

func TestADR031AmendmentNamesTheTwoTemplatesAndTheProjectsSocketOnly(t *testing.T) {
	adr := readDoc(t, "docs/adr/ADR-031-remote-operator-console.md")
	i := strings.Index(adr, "**Amendment (ADR-033 S5, #1118")
	if i < 0 {
		t.Fatal("ADR-031 lacks the S5 amendment")
	}
	am := adr[i:]
	if j := strings.Index(am, "\n## "); j >= 0 {
		am = am[:j]
	}
	for _, want := range []string{"GET/HEAD, plus the two `POST` templates", "`/projects` and `/projects/{name}/onboard`", "only** to the projects socket", "the dashboard socket stays read-only",
		"the admin socket is never reached", "`Origin` is **required**", "X-Cirak-Console-Action: 1", "Sec-Fetch-Site: same-origin", "no query string", "application/json", "at most 4 KiB", "zero** calls to either socket"} {
		if !strings.Contains(am, want) {
			t.Errorf("the amendment lacks %q", want)
		}
	}
	// the three places that said "GET/HEAD only" now point at the amendment
	for _, want := range []string{"plus, since the ADR-033 S5 amendment below, exactly two POST templates", "amended by ADR-033 S5: `POST` on exactly two templates", "(Amended by ADR-033 S5: the gate is no longer \"GET/HEAD only\"", "(Amended by ADR-033 S5: the two write templates"} {
		if !strings.Contains(adr, want) {
			t.Errorf("ADR-031 lacks %q", want)
		}
	}
}

func TestContractsDescribesTheWriteSurfaceAsBuilt(t *testing.T) {
	c := readDoc(t, "docs/CONTRACTS.md")
	i := strings.Index(c, "### ADR-033 S5: the console write surface")
	if i < 0 {
		t.Fatal("CONTRACTS lacks the S5 section")
	}
	sec := c[i:]
	if j := strings.Index(sec[10:], "\n### "); j >= 0 {
		sec = sec[:j+10]
	}
	for _, want := range []string{"`POST /projects` and `POST /projects/{name}/onboard`", "console.projects_socket", "CIRAK_CONSOLE_PROJECTS_SOCKET", "`0700`", "`0600`",
		"`Origin` **required**", "X-Cirak-Console-Action", "`Sec-Fetch-Site`", "`Content-Type` exactly `application/json`", "4 KiB", "Every refusal makes zero calls to either socket",
		"No client header, cookie, `Authorization`", "`trust_instructions` is always `false`", "no delete, no pause", "`source=console_gate`", "`source=console_socket`",
		"`Source` method set is the same", "never dialled for a `POST`", "Residual (ADR-033 section 10, recorded, not a control)", "can connect to the `0600` projects socket directly"} {
		if !strings.Contains(sec, want) {
			t.Errorf("the CONTRACTS section lacks %q", want)
		}
	}
	for _, bad := range []string{"guarantees that a same-user", "prevents a same-user", "protects against a same-user"} {
		if strings.Contains(sec, bad) {
			t.Errorf("the section claims a control for the same-UID residual: %q", bad)
		}
	}
	doc := readDoc(t, "docs/internal/CONSOLE.md")
	if !strings.Contains(doc, "| `console.projects_socket` | `CIRAK_CONSOLE_PROJECTS_SOCKET` |") || !strings.Contains(doc, "Never the same path as `console.socket`") {
		t.Error("CONSOLE.md does not document console.projects_socket")
	}
}
