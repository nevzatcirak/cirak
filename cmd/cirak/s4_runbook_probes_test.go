package main

import (
	"regexp"
	"strings"
	"testing"
)

// The sitting section of the ADR-035 S4 runbook ("The remaining probes in one sitting") is steps nobody has run, so a test can pin only its shape and its safety
// (review #1407 of PR #1399, task #1413): probe d is last and its restore block does not depend on the removal block's shell, no add or remove restarts the
// service the sitting is not driving, no secret-shaped string, every `cirak <word>` is a real command, probe h writes where its check reads, and the probe prompts
// give an idempotency key of the length the tool accepts.

func sittingSection(t *testing.T) string {
	t.Helper()
	rb := docText(t, "docs/runbooks/ADR-035-S4-live-check.md")
	i := strings.Index(rb, "### The remaining probes in one sitting")
	j := strings.Index(rb, "### Evidence")
	if i < 0 || j < i {
		t.Fatal("the sitting section is missing")
	}
	return rb[i:j]
}

func probeBlock(t *testing.T, sec, name string) string {
	t.Helper()
	i := strings.Index(sec, "#### "+name+". ")
	if i < 0 {
		t.Fatalf("probe %s is missing", name)
	}
	rest := sec[i+5:]
	if j := strings.Index(rest, "\n#### "); j >= 0 {
		return sec[i : i+5+j]
	}
	return sec[i:]
}

func TestS4SittingProbeDIsLastAndItsRestoreStandsAlone(t *testing.T) {
	sec := sittingSection(t)
	var heads []string
	for _, m := range regexp.MustCompile(`(?m)^#### ([A-Za-z0-9]+)\. `).FindAllStringSubmatch(sec, -1) {
		heads = append(heads, m[1])
	}
	if got := strings.Join(heads, ","); got != "S0,v,b,e,h,k,d" {
		t.Errorf("probe order %s: want S0,v,b,e,h,k,d (d takes bwrap away, so it is last)", got)
	}
	d := probeBlock(t, sec, "d")
	// the removal block either stops unless bwrap is the path the restore block names, or stores the path for it
	restore := d[strings.Index(d, "always run this"):]
	if strings.Contains(restore, "B=/usr/bin/bwrap") && !regexp.MustCompile(`(?s)test "\$B" = /usr/bin/bwrap|\[ "\$B" = /usr/bin/bwrap`).MatchString(d[:strings.Index(d, "always run this")]) {
		t.Error("the restore block hard-codes /usr/bin/bwrap but the removal block does not stop unless bwrap is there")
	}
	if !strings.Contains(restore, ".s4-off") || !strings.Contains(restore, "mv ") {
		t.Errorf("the restore block does not move the file back:\n%s", restore)
	}
}

func TestS4SittingWorkerAddAndRemoveDoNotRestartTheService(t *testing.T) {
	sec := sittingSection(t)
	for _, line := range strings.Split(sec, "\n") {
		l := strings.TrimSpace(line)
		if (strings.HasPrefix(l, "cirak worker add ") || strings.HasPrefix(l, "cirak worker remove ")) && !strings.Contains(l, "--no-restart") {
			t.Errorf("restarts the service the sitting does not drive: %q", l)
		}
	}
	if !strings.Contains(sec, "cirak serve") || !strings.Contains(sec, "stop and start the throwaway") {
		t.Error("the sitting never says to stop and start the throwaway cirak serve after a worker add or remove")
	}
}

func TestS4SittingIsSafeAndOnlyNamesRealCommands(t *testing.T) {
	sec := sittingSection(t)
	for _, bad := range []string{"ghp_", "github_pat_", "sk-ant-", "BEGIN PRIVATE KEY", "gho_"} {
		if strings.Contains(sec, bad) {
			t.Errorf("a secret-shaped string %q", bad)
		}
	}
	real := map[string]bool{"worker": true, "doctor": true, "restart": true, "serve": true, "config": true, "init": true, "claude": true}
	for _, m := range regexp.MustCompile("(?m)(?:^|[`$( ;])cirak ([a-z][a-z-]*)").FindAllStringSubmatch(sec, -1) {
		if !real[m[1]] {
			t.Errorf("`cirak %s` is not a command", m[1])
		}
	}
}

func TestS4SittingProbeHWritesWhereItsCheckReads(t *testing.T) {
	h := probeBlock(t, sittingSection(t), "h")
	if strings.Contains(h, "> /tmp/s4-same") {
		t.Error("probe h writes the literal /tmp/s4-same, but its check reads /tmp/cw-<w>/s4-same (TMPDIR of the worker)")
	}
	if !strings.Contains(h, `"$TMPDIR/s4-same"`) || !strings.Contains(h, "/tmp/cw-a/s4-same") {
		t.Error("probe h does not write to $TMPDIR/s4-same and read /tmp/cw-<w>/s4-same")
	}
	if !strings.Contains(h, "U11") || !strings.Contains(h, "per-user temp") {
		t.Error("probe h has no own step for U11, the sandbox's per-user temp directory")
	}
}

func TestS4SittingPromptsStateTheIdempotencyKeyBounds(t *testing.T) {
	sec := sittingSection(t)
	if !strings.Contains(sec, "8 to 128 characters") {
		t.Error("the idempotency_key bounds (8 to 128 characters) are not stated")
	}
	k := probeBlock(t, sec, "k")
	if !strings.Contains(k, "set -o pipefail; go test") && !strings.Contains(k, "PIPESTATUS") {
		t.Error("probe k reports the exit status of tail, not of go test")
	}
}
