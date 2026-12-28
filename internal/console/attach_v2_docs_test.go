package console

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Task #1201 (D72 items 1 and 2): ADR-037 records the two decisions and an as-built note of the folder session picker and the dashboard socket; CONSOLE.md,
// the RC8 runbook, the extension's README and CONTRACTS tell the operator the same. Each code citation of the note names the line where the cited thing is.

func TestADR037AttachV2NoteRecordsTheDecisionsAndWhatWasBuilt(t *testing.T) {
	adr := readDoc(t, "docs/adr/ADR-037-console-to-vscode-attach.md")
	i := strings.Index(adr, "**Decided (D72, 2026-12-16, items 1 and 2).**")
	if i < 0 {
		t.Fatal("ADR-037 lacks the D72 decision of DESIGN-QUESTIONs 1 and 2")
	}
	note := adr[i:]
	if j := strings.Index(note, "\n### "); j >= 0 {
		note = note[:j]
	}
	for _, want := range []string{
		"option **(c)**", "option **(a)**", "**As built (task #1201", "`onStartupFinished`", "`capabilities.untrustedWorkspaces.supported = false`", "`workspace.isTrusted`",
		"`onDidGrantWorkspaceTrust`", "https://code.visualstudio.com/api/references/activation-events", "https://code.visualstudio.com/api/extension-guides/workspace-trust", "2026-12-16",
		"`cirakAttach.consoleSocket`", "exactly `0700`", "exactly `0600`", "`srw-------`", "GET only", "4 MiB", "5 s", "byte-equal", "not archived",
		"**exactly one attachable**", "quick pick", "watch-only", "writer confirmation", "re-read", "No console page over the socket", "`--print-settings`",
		"The pin changed", "same-UID residual", "peer credential", "UNVERIFIED",
	} {
		if !strings.Contains(note, want) {
			t.Errorf("the #1201 note lacks %q", want)
		}
	}
	for doc, wants := range map[string][]string{
		"docs/internal/CONSOLE.md":           {"task #1201", "D72 items 1 and 2", "cirakAttach.consoleSocket", "exactly one", "Tell me when it is idle", "UNVERIFIED"},
		"docs/evidence/RC8_RUNBOOK.md":     {"task #1201", "not in the `v0.1.0-rc.8` tag", "cirakAttach.consoleSocket", "Attach to opencode:<id>", "Verdict (folder picker)"},
		"extension/cirak-attach/README.md": {"cirakAttach.consoleSocket", "exactly one of `consoleSocket` and `consoleUrl`", "node --test test/*.test.ts"},
		"docs/CONTRACTS.md":                {"ADR-037 ATTACH-V2", "cirakAttach.consoleSocket", "exactly one", "Live behaviour is UNVERIFIED"},
	} {
		s := readDoc(t, doc)
		for _, want := range wants {
			if !strings.Contains(s, want) {
				t.Errorf("%s lacks %q", doc, want)
			}
		}
	}
}

// The code citations of the #1201 note and of the runbook's after-rc.8 paragraph point at the line of the thing they name.
func TestAttachV2CitationsNameTheirLine(t *testing.T) {
	for _, c := range []struct{ file, line, want string }{
		{"extension/cirak-attach/package.json", "11", `"onStartupFinished"`},
		{"extension/cirak-attach/package.json", "14", `"untrustedWorkspaces": { "supported": false`},
		{"extension/cirak-attach/src/extension.ts", "392", "export async function activate("},
		{"extension/cirak-attach/src/extension.ts", "262", "export async function handleFolders("},
		{"extension/cirak-attach/src/extension.ts", "152", "async function attachFlow("},
		{"extension/cirak-attach/src/extension.ts", "87", "function labels("},
		{"extension/cirak-attach/src/core.ts", "372", "export function consoleEndpoint("},
		{"extension/cirak-attach/src/core.ts", "401", "export function checkConsoleSocket("},
		{"extension/cirak-attach/src/core.ts", "426", "export function sessionsInFolder("},
		{"extension/cirak-attach/src/core.ts", "478", "export function planFolder("},
		{"extension/cirak-attach/src/transport.ts", "9", "export const MAX_BODY = 4 * 1024 * 1024;"},
		{"extension/cirak-attach/src/transport.ts", "10", "export const TIMEOUT_MS = 5000;"},
		{"extension/cirak-attach/src/transport.ts", "37", "const PATH_RE ="},
		{"extension/cirak-attach/src/transport.ts", "49", "export function checkSocket("},
		{"extension/cirak-attach/src/transport.ts", "67", "export function getJsonOverSocket("},
		{"extension/cirak-attach/src/transport.ts", "118", "export async function getJsonOverUrl("},
		{"cmd/cirak/console_settings.go", "81", `out["cirakAttach.consoleSocket"] = dash.Socket`},
	} {
		b, err := os.ReadFile(filepath.Join("..", "..", c.file))
		if err != nil {
			t.Fatal(err)
		}
		n, _ := strconv.Atoi(c.line)
		lines := strings.Split(string(b), "\n")
		if n < 1 || n > len(lines) || !strings.Contains(lines[n-1], c.want) {
			t.Errorf("%s:%s does not hold %q", c.file, c.line, c.want)
		}
	}
	// The ADR's "As built" cites the live lines (checked above); the runbook's after-rc.8 paragraph keeps the lines of the #1201 PR head it names.
	for doc, cites := range map[string][]string{
		"docs/adr/ADR-037-console-to-vscode-attach.md": {"`extension/cirak-attach/src/core.ts:372`", "`core.ts:401`"},
		"docs/evidence/RC8_RUNBOOK.md":                 {"`extension/cirak-attach/src/core.ts:348`", "`extension/cirak-attach/src/core.ts:377`"},
	} {
		s := readDoc(t, doc)
		for _, cite := range cites {
			if !strings.Contains(s, cite) {
				t.Errorf("%s lacks the citation %s", doc, cite)
			}
		}
	}
}
