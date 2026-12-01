package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

// R664-FIX-1: the strict command-list guard after S4 merged, token help, a fail-closed --restart, and the doctor
// quick-tunnel hint that reuses the S4 host parser.

func TestR664ConnectIsListedAsExperimentalAndMatchesItsOwnUsage(t *testing.T) {
	var row *commandInfo
	for i := range commandHelp {
		if commandHelp[i].name == "connect" {
			row = &commandHelp[i]
		}
	}
	if row == nil {
		t.Fatal("connect is dispatched by main and must be in the command list")
	}
	if !strings.Contains(strings.ToLower(row.summary), "experimental") || !strings.Contains(row.summary, "tunnel") {
		t.Errorf("the connect row must say the tunnel is experimental: %q", row.summary)
	}
	if !strings.Contains(connectUsage, "EXPERIMENTAL") {
		t.Error("connect's own usage no longer labels the tunnel EXPERIMENTAL: update the list row too")
	}
	var b bytes.Buffer
	printUsage(&b)
	if !strings.Contains(b.String(), "cirak connect") {
		t.Errorf("cirak help does not show connect:\n%s", b.String())
	}
}

func TestR664TokenHelpPrintsUsageOnStdoutAndExitsZero(t *testing.T) {
	for _, a := range [][]string{{"--help"}, {"-h"}, {"rotate", "--help"}, {"rotate", "-h"}} {
		h := newRotHarness(t)
		code := runToken(a, h.deps2())
		if code != 0 {
			t.Errorf("token %v: exit %d, want 0", a, code)
		}
		if !strings.Contains(h.out.String(), "usage: cirak token rotate") {
			t.Errorf("token %v: usage is not on stdout: stdout=%q stderr=%q", a, h.out.String(), h.errb.String())
		}
		if got := h.tokenFiles(); len(got) != 1 {
			t.Errorf("token %v wrote files: %v", a, got)
		}
	}
	// a wrong word is still a usage error on stderr
	h := newRotHarness(t)
	if code := runToken([]string{"bogus"}, h.deps2()); code != 2 || h.out.String() != "" {
		t.Errorf("token bogus: exit %d stdout %q", code, h.out.String())
	}
}

func TestR664RestartFailsClosedWhenTheServiceStateCannotBeRead(t *testing.T) {
	h := newRotHarness(t)
	h.runner.output["systemctl --user show-environment"] = "A=b\n"
	h.runner.errs["systemctl --user is-active cirak.service"] = errors.New("permission denied")
	oldCfg := readF(t, h.cfg.Path)
	if code := h.rotate("--restart"); code != 1 {
		t.Fatalf("exit %d, want 1: %s", code, h.all())
	}
	if got := h.tokenFiles(); len(got) != 1 {
		t.Errorf("a refused restart must write no token file: %v", got)
	}
	if readF(t, h.cfg.Path) != oldCfg {
		t.Error("a refused restart must leave the config as it was")
	}
	if !strings.Contains(h.errb.String(), "state of the user service") {
		t.Errorf("the refusal must say the service state could not be read: %s", h.errb.String())
	}
	for _, c := range h.runner.calls {
		if c.kind == "run" {
			t.Errorf("a service command ran: %+v", c)
		}
	}
	// without --restart the same unreadable state is not an obstacle to the rotation itself
	h2 := newRotHarness(t)
	h2.runner.output["systemctl --user show-environment"] = "A=b\n"
	h2.runner.errs["systemctl --user is-active cirak.service"] = errors.New("permission denied")
	if code := h2.rotate(); code != 0 {
		t.Errorf("plain rotate with an unreadable state: exit %d: %s", code, h2.all())
	}
}

func TestR664TunnelHintUsesTheConnectHostParser(t *testing.T) {
	hint := func(origin string) string {
		var out strings.Builder
		rep := &report{out: &out}
		checkTunnelOrigin(rep, func(k string) string {
			if k == "CIRAK_PUBLIC_ORIGIN" {
				return origin
			}
			return ""
		})
		return out.String()
	}
	if !strings.Contains(hint("https://random-words-here.trycloudflare.com"), "random-words-here.trycloudflare.com") {
		t.Error("a real quick-tunnel origin must get the hint")
	}
	for _, origin := range []string{
		"https://api.trycloudflare.com", // cloudflared's own endpoint, not a tunnel
		"https://a.b.trycloudflare.com", "https://A.trycloudflare.com", "https://x.trycloudflare.com:8443",
		"https://x.trycloudflare.com/mcp", "http://x.trycloudflare.com", "https://u@x.trycloudflare.com",
	} {
		if got := hint(origin); got != "" {
			t.Errorf("%q must get no hint (it is not what connect would accept): %q", origin, got)
		}
	}
}
