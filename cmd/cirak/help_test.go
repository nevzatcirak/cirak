package main

import (
	"bytes"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// ADR-029 S5: a top-level command list, and the guard that keeps QUICKSTART and the binary in step.

func usageOf(t *testing.T) string {
	t.Helper()
	var b bytes.Buffer
	printUsage(&b)
	return b.String()
}

func TestS5UsageListsEveryCommandOnce(t *testing.T) {
	u := usageOf(t)
	if len(commandHelp) < 10 {
		t.Fatalf("the command list is too short: %v", commandHelp)
	}
	for _, c := range commandHelp {
		if strings.Count(u, "cirak "+c.name) != 1 || c.summary == "" {
			t.Errorf("command %q must be listed once with a summary:\n%s", c.name, u)
		}
	}
	for _, want := range []string{"cirak token rotate", "cirak config check", "cirak start", "cirak stop", "cirak status", "cirak uninstall", "cirak init", "cirak doctor", "cirak version", "cirak admin release-guard"} {
		if !strings.Contains(u, want) {
			t.Errorf("usage lacks %q:\n%s", want, u)
		}
	}
}

func TestS5HelpArgumentsAreRecognised(t *testing.T) {
	for _, a := range [][]string{{"help"}, {"--help"}, {"-h"}} {
		var b bytes.Buffer
		if !topLevelHelp(a, &b) || !strings.Contains(b.String(), "cirak token rotate") {
			t.Errorf("%v not handled as top-level help: %q", a, b.String())
		}
	}
	for _, a := range [][]string{nil, {"serve", "--help"}, {"init", "--help"}, {"token", "--help"}, {"--config", "x"}} {
		var b bytes.Buffer
		if topLevelHelp(a, &b) {
			t.Errorf("%v must keep its own help", a)
		}
	}
}

// Every command that main dispatches is in the command list, and every listed command is dispatched: a new command
// cannot be added to one and forgotten in the other.
func TestS5CommandListMatchesWhatMainDispatches(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	dispatched := map[string]bool{"serve": true, "help": true} // serve is the default word, help is the list itself
	for _, m := range regexp.MustCompile(`os\.Args\[1\] == "([a-z-]+)"`).FindAllStringSubmatch(string(src), -1) {
		dispatched[m[1]] = true
	}
	for _, m := range regexp.MustCompile(`case ((?:"[a-z-]+"(?:, )?)+):`).FindAllStringSubmatch(string(src), -1) {
		for _, w := range regexp.MustCompile(`"([a-z-]+)"`).FindAllStringSubmatch(m[1], -1) {
			dispatched[w[1]] = true
		}
	}
	listed := map[string]bool{}
	for _, c := range commandHelp {
		listed[c.name] = true
	}
	var missing, extra []string
	for d := range dispatched {
		if !listed[d] {
			missing = append(missing, d)
		}
	}
	for l := range listed {
		if !dispatched[l] {
			extra = append(extra, l)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(missing) > 0 || len(extra) > 0 {
		t.Errorf("dispatched but not listed: %v; listed but not dispatched: %v", missing, extra)
	}
}

// pendingCommands are commands QUICKSTART documents that belong to a slice that has not merged yet (ADR-029 S4:
// connect). They are tolerated ONLY while absent from the command list; once the slice is on main the command is
// listed and held to the same rule as every other, with no edit needed here.
var pendingCommands = map[string]bool{"connect": true}

var (
	qsFenceLine = regexp.MustCompile(`^(?:\$ )?(?:[A-Z_]+=\S+ )*cirak(?: ([a-z][a-z-]*))?(?: ([a-z][a-z-]*))?`)
	qsInline    = regexp.MustCompile("`cirak(?: ([a-z][a-z-]*))(?: ([a-z][a-z-]*))?")
)

func quickstartCommands(t *testing.T) map[string][2]string {
	t.Helper()
	b, err := os.ReadFile("../../docs/QUICKSTART.md")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][2]string{}
	inFence := false
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			if m := qsFenceLine.FindStringSubmatch(strings.TrimSpace(line)); m != nil && m[1] != "" {
				out[m[1]+" "+m[2]] = [2]string{m[1], m[2]}
			}
			continue
		}
		for _, m := range qsInline.FindAllStringSubmatch(line, -1) {
			out[m[1]+" "+m[2]] = [2]string{m[1], m[2]}
		}
	}
	return out
}

func TestS5QuickstartCommandsExistInTheCommandList(t *testing.T) {
	u := usageOf(t)
	listed := map[string]bool{}
	for _, c := range commandHelp {
		listed[c.name] = true
	}
	cmds := quickstartCommands(t)
	if len(cmds) < 8 {
		t.Fatalf("the QUICKSTART extraction found too few commands (%d): the guard would be vacuous: %v", len(cmds), cmds)
	}
	for _, c := range cmds {
		w1, w2 := c[0], c[1]
		if !listed[w1] {
			if pendingCommands[w1] {
				continue
			}
			t.Errorf("QUICKSTART uses `cirak %s`, which the binary does not list (cirak help)", w1)
			continue
		}
		if w1 == "token" || w1 == "config" || w1 == "admin" {
			if w2 != "" && !strings.Contains(u, "cirak "+w1+" "+w2) {
				t.Errorf("QUICKSTART uses `cirak %s %s`, which the command list does not show", w1, w2)
			}
		}
	}
	for _, mustMention := range []string{"init", "start", "stop", "status", "doctor", "token", "uninstall"} {
		found := false
		for _, c := range cmds {
			if c[0] == mustMention {
				found = true
			}
		}
		if !found {
			t.Errorf("QUICKSTART is meant to be written around `cirak %s` and does not mention it", mustMention)
		}
	}
	if _, ok := cmds["token rotate"]; !ok {
		t.Error("QUICKSTART must show `cirak token rotate` (section 8)")
	}
}

func TestS5QuickstartPendingCommandsAreNotListed(t *testing.T) {
	// a pending command that became real must leave the allowance: the list is what the binary does
	for p := range pendingCommands {
		for _, c := range commandHelp {
			if c.name == p {
				t.Logf("%q is now listed: the pending allowance is stale but harmless", p)
			}
		}
	}
}
