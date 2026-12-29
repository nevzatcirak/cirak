package console

import (
	"strings"
	"testing"
)

// D91 (task #1448): the amendments are part of the same PR. These tests keep the words that make the fourth template bounded.

func TestADR031AmendmentNamesTheFourthTemplateAndItsOwnSocket(t *testing.T) {
	adr := readDoc(t, "docs/adr/ADR-031-remote-operator-console.md")
	i := strings.Index(adr, "**Amendment (D91, task #1448).**")
	if i < 0 {
		t.Fatal("ADR-031 lacks the D91 amendment")
	}
	am := adr[i:]
	if j := strings.Index(am, "\n\n"); j >= 0 {
		am = am[:j]
	}
	for _, want := range []string{"fourth", "`/workers/add`", "only** to a fourth `0700` Unix socket, `console.workers_socket`", "never carry it", "does not exist", "no unknown or duplicate key, no backslash",
		"never the repository or the login source", "`GET /workers/add`", "`GET /workers/add/{name}`", "refuses every method but `GET` and `HEAD`", "ADR-040 section 12"} {
		if !strings.Contains(am, want) {
			t.Errorf("the amendment lacks %q", want)
		}
	}
}

func TestADR040RecordsTheAddWorkerAsBuiltAndItsLimits(t *testing.T) {
	adr := readDoc(t, "docs/adr/ADR-040-console-permissions-and-live-view.md")
	i := strings.Index(adr, "## 12. As built (task #1448, D91)")
	if i < 0 {
		t.Fatal("ADR-040 lacks section 12")
	}
	blk := adr[i:]
	for _, want := range []string{"enabled only where the Bridge runs as another uid", "`extensionsOwnerGate`", "on **every request**", "`checkWorkersSocketOwner`", "`same_user`", "`owner_unknown`", "`claudeDenyList`",
		"`console.DecodeWorkerAdd`", "`exists`", "`busy`", "No restart inside the request", "`restart_pending`", "`rolled_back`", "holds no token", "systemd-run --user", "`Resume`", "30 minutes",
		"`rollback_failed`", "Limit:", "never comes back", "Never the repository", "`dashboard-extensions.js`", "32 KiB", "ADR-038 A2 (#1450)", "container mode, D89",
		"`workers_same_user`", "`workerUIDsOf`", "every Claude worker", "starts busy", "take no lock", "no restart path yet"} {
		if !strings.Contains(blk, want) {
			t.Errorf("section 12 lacks %q", want)
		}
	}
	if !strings.Contains(adr, "`TestOnlySevenPostTemplatesExist`") {
		t.Error("ADR-040 does not name the exact-set test of four templates")
	}
	doc := readDoc(t, "docs/internal/CONSOLE.md")
	for _, want := range []string{"`console.workers_socket`", "`CIRAK_CONSOLE_WORKERS_SOCKET`", "Add a worker from the console", "you select the repository yourself", "container mode", "rolled_back", "ONE token", "one writer"} {
		if !strings.Contains(doc, want) {
			t.Errorf("CONSOLE.md lacks %q", want)
		}
	}
}
