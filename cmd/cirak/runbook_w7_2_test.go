package main

import (
	"regexp"
	"strings"
	"testing"
)

// W7-RUNBOOK-2 (task #1567): the runbook after WIRE-1a, WIRE-1b slice 1, HP2 to HP4 and UP1. It is still steps nobody has run, so the test pins what the page
// promises: the root-only host preparation comes first and alone, each of its changes says how to undo it and what it costs in disk; the live config keeps
// workspace.provider host and the page says which step needs the live Bridge restarted; the six live steps of ADR-038 A3 section 5 and the probes of A2 sections
// 11 to 13 are steps of their own; every BLOCKED step names what it waits for; and no line quotes a refusal the code does not have.

func TestW7RunbookHostPreparationComesFirstWithUndoAndDisk(t *testing.T) {
	rb := readW7(t)
	a := strings.Index(rb, "## Part A. Host preparation (root only, can be done on an earlier day)")
	b := strings.Index(rb, "## Part B. The sitting")
	one := strings.Index(rb, "## 1. The host and the rootless daemon")
	app := strings.Index(rb, "## Appendix A. The hand steps of Part A")
	two := strings.Index(rb, "## 2. The image and the configuration")
	// W7-SCRIPT (#1692): Part A is "run the script"; the hand steps of section 1 are Appendix A, after Part B
	if a < 0 || b < 0 || !(a < b && b < two && two < app && app < one) {
		t.Fatalf("Part A (%d) must come before Part B (%d) and section 2 (%d), and the hand steps (appendix %d, section 1 at %d) after them", a, b, two, app, one)
	}
	part := rb[a:b]
	for _, want := range []string{"| Step | What it changes on the host | How to undo it | Disk |", "19 GB were free on 2026-12-22 09:14Z", "max(10 GiB, 2 × `disk_gib`)"} {
		if !strings.Contains(part, want) {
			t.Errorf("Part A lacks %q", want)
		}
	}
	steps := w7Steps(t, rb)
	for _, id := range []string{"1.2", "1.4"} {
		for _, want := range []string{"Changes on the host:", "Undo:", "Disk:"} {
			if !strings.Contains(steps[id], want) {
				t.Errorf("step %s lacks %q", id, want)
			}
		}
	}
}

func TestW7RunbookKeepsTheLiveConfigOnHostAndSaysWhatRestarts(t *testing.T) {
	rb := readW7(t)
	for _, want := range []string{
		"The live config keeps `workspace.provider` `host` until section 3 passes on a scratch config",
		"No step of this page restarts the live Bridge",
		"names a template, which needs a non-host workspace.provider",
	} {
		if !strings.Contains(rb, want) {
			t.Errorf("the runbook lacks %q", want)
		}
	}
	if !strings.Contains(readSource(t, "../../internal/workspace/settings.go"), "names a template, which needs a non-host workspace.provider") {
		t.Error("the host-provider refusal of a templated root is no longer in settings.go: re-read the rollback")
	}
	// a refusal word the code does not have (it was written before the create path) is gone
	if strings.Contains(rb, "workspace_provider_off") {
		t.Error("the runbook quotes workspace_provider_off, which no code returns")
	}
}

func TestW7RunbookHasTheA3RelayStepsAndTheA2Probes(t *testing.T) {
	rb := readW7(t)
	steps := w7Steps(t, rb)
	want := map[string][]string{
		"7.1": {"relay 4096", "id -u", "1 MiB"},
		"7.2": {"half-close", "EOF"},
		"7.3": {"ExecIDs", "200", "64", "PidsLimit"},
		"7.4": {"docker restart"},
		"7.5": {"Engine.Refused()"},
		"7.6": {"D96"},
		"8.1": {"/run/secrets/", "0640", "u:cirak-ws:r--"},
		"8.2": {"apiKeySource", "claude_oauth_token", "--claude-token-file"},
		"8.3": {".config/opencode/opencode.json", "ocrender"},
	}
	for id, words := range want {
		s, ok := steps[id]
		if !ok {
			t.Errorf("no step %s", id)
			continue
		}
		for _, w := range words {
			if !strings.Contains(s, w) {
				t.Errorf("step %s lacks %q", id, w)
			}
		}
		if !strings.Contains(s, "Recorded in:") {
			t.Errorf("step %s does not say where its result is recorded", id)
		}
	}
	if !strings.Contains(rb, "## 7. The exec relay (ADR-038 A3 section 5)") || !strings.Contains(rb, "## 8. Profile and credential probes (ADR-038 A2 sections 11 to 13)") {
		t.Error("the A3 and A2 sections are not headed as such")
	}
	// the relay's binary path is the provider's own
	if !strings.Contains(rb, "/opt/cirak/bin/cirak-ws-run relay 4096") || !strings.Contains(readSource(t, "../../internal/workspace/docker/apps.go"), `WrapperPath    = AppsMount + "/bin/cirak-ws-run"`) {
		t.Error("the relay steps do not run the wrapper at the provider's WrapperPath")
	}
	// every relay is the wrapper at that path (a bare name would run whatever the image's PATH finds)
	if n, m := strings.Count(rb, "cirak-ws-run relay "), strings.Count(rb, "/opt/cirak/bin/cirak-ws-run relay "); n < 10 || n != m+strings.Count(rb, "`cirak-ws-run relay ") {
		t.Errorf("a relay is not run as /opt/cirak/bin/cirak-ws-run (%d relays, %d at the path)", n, m)
	}
	// A3 asks whether the daemon keeps the finished exec ids: 7.3 reads their count after the 200
	if !strings.Contains(steps["7.3"], "ws docker inspect --format '{{len .ExecIDs}}' cirak-w7-relay") {
		t.Error("step 7.3 does not read the container's ExecIDs")
	}
	// option B or C waits for the decision that chose A
	if !strings.Contains(steps["7.6"], "Waits for: D96 ") {
		t.Error("step 7.6 does not wait for D96")
	}
	// 8.3 names the target the provider binds the rendered file at
	if !strings.Contains(steps["8.3"], "`/home/ws/.config/opencode/opencode.json` (`profOpenCodeTarget`") ||
		!strings.Contains(readSource(t, "../../internal/workspace/docker/profile.go"), `profOpenCodeTarget = "/home/ws/.config/opencode/opencode.json"`) {
		t.Error("step 8.3 does not name the provider's profOpenCodeTarget")
	}
	// a token is only ever typed by the maintainer on the host, never written into the page
	// and typed without an echo (review #1574 P3-4): the prompt is silent
	if !strings.Contains(steps["8.2"], "read -rs") {
		t.Error("step 8.2 does not read the token silently (read -rs)")
	}
	if !strings.Contains(steps["8.2"], "typed by the maintainer") || regexp.MustCompile(`(?i)CLAUDE_CODE_OAUTH_TOKEN=\S`).MatchString(rb) {
		t.Error("step 8.2 does not leave the token to the maintainer, or the page sets it")
	}
}

// Every BLOCKED step names the task (or the decision) it waits for.
func TestW7RunbookEveryBlockedStepNamesWhatItWaitsFor(t *testing.T) {
	rb := readW7(t)
	for id, s := range w7Steps(t, rb) {
		if !strings.Contains(s, "**BLOCKED**") {
			continue
		}
		if !regexp.MustCompile(`Waits for: [^\n]*(#\d+|D\d+|DQ-\d+)`).MatchString(s) {
			t.Errorf("BLOCKED step %s does not say what it waits for (a task number, a D-item or a DESIGN-QUESTION)", id)
		}
	}
	if !strings.Contains(rb, "`main` (`1af2255`)") {
		t.Error("the page does not name the main it was checked against")
	}
}
