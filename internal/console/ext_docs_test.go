package console

import (
	"strings"
	"testing"
)

// D85 item 4: the amendments are part of the same PR. These tests keep the words that make the third template bounded.

func TestADR031AmendmentNamesTheThirdTemplateAndItsOwnSocket(t *testing.T) {
	adr := readDoc(t, "docs/adr/ADR-031-remote-operator-console.md")
	i := strings.Index(adr, "**Amendment (D85 item 4, task #1311).**")
	if i < 0 {
		t.Fatal("ADR-031 lacks the D85 item 4 amendment")
	}
	am := adr[i:]
	if j := strings.Index(am, "\n\n"); j >= 0 {
		am = am[:j]
	}
	for _, want := range []string{"third", "`/workers/{name}/extensions/approve`", "only** to a third `0700` Unix socket, `console.extensions_socket`", "never carry it", "does not exist",
		`{"digest":"<64 lower-case hex>"}`, "no session store and no CSRF token", "secret plus the identity pair", "`GET /workers/{name}/extensions`", "`/dashboard-extensions.js`", "refuses every method but `GET` and `HEAD`"} {
		if !strings.Contains(am, want) {
			t.Errorf("the amendment lacks %q", want)
		}
	}
}

func TestOtherDocsRecordTheApprovalAsBuiltAndItsLimits(t *testing.T) {
	adr35 := readDoc(t, "docs/adr/ADR-035-claude-worker-profile.md")
	i := strings.Index(adr35, "**As built (task #1311, D85 item 4")
	if i < 0 {
		t.Fatal("ADR-035 lacks the As built block")
	}
	blk := adr35[i:]
	if j := strings.Index(blk, "\n"); j >= 0 {
		blk = blk[:j]
	}
	for _, want := range []string{"`denied`", "never approvable", "`stale`", "SHA-256 of the **approved and the observed names**", "minus denied ones", "No approval through MCP, ever", "source=console_gate", "source=console_socket",
		"fail-closed same-uid rule is built", "no link to the page", "no JSON twin", "not yet one function"} {
		if !strings.Contains(blk, want) {
			t.Errorf("the ADR-035 block lacks %q", want)
		}
	}
	if !strings.Contains(readDoc(t, "docs/adr/ADR-040-console-permissions-and-live-view.md"), "TestOnlySevenPostTemplatesExist") {
		t.Error("ADR-040 does not name the exact-set test")
	}
	adr40 := readDoc(t, "docs/adr/ADR-040-console-permissions-and-live-view.md")
	for _, want := range []string{"Same-uid rule (task #1359", "`extensionsOwnerGate`", "`same_user`", "`owner_unknown`", "`checkExtensionsSocketOwner`", "every approval", "offers no approve control",
		"effective deny list", "Workers are denied the socket (task #1368", "`claudeDenyList`", "any backslash", "last writer wins", "another network namespace"} {
		if !strings.Contains(adr40, want) {
			t.Errorf("ADR-040 section 11 lacks %q", want)
		}
	}
	if !strings.Contains(readDoc(t, "docs/internal/CONSOLE.md"), "Same-uid rule (ADR-040 3.1, fail closed)") || !strings.Contains(readDoc(t, "docs/internal/CONSOLE.md"), "added to every Claude worker run's deny paths") {
		t.Error("CONSOLE.md does not state the same-uid rule")
	}
	if !strings.Contains(readDoc(t, "docs/adr/ADR-023-dashboard.md"), "One write, one script (D85 item 4, task #1311)") {
		t.Error("ADR-023 A1.6 does not record the one POST script")
	}
	if !strings.Contains(readDoc(t, "docs/internal/CONSOLE.md"), "| `console.extensions_socket` | `CIRAK_CONSOLE_EXTENSIONS_SOCKET` |") {
		t.Error("CONSOLE.md does not document console.extensions_socket")
	}
}
