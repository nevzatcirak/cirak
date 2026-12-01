package main

import (
	"strings"
	"testing"
	"time"
)

// ADR-029 S5: doctor hints. A tunnel URL changes whenever the tunnel restarts, and an expiring token is rotated with
// `cirak token rotate`. Hints never change the exit code.

func TestS5TunnelHintNamesTheQuickTunnelAndWhatToDo(t *testing.T) {
	rep := &report{out: &strings.Builder{}}
	var out strings.Builder
	rep.out = &out
	checkTunnelOrigin(rep, func(k string) string {
		if k == "CIRAK_PUBLIC_ORIGIN" {
			return "https://random-words-here.trycloudflare.com"
		}
		return ""
	})
	for _, want := range []string{"hint", "random-words-here.trycloudflare.com", "changes", "cirak connect"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the hint lacks %q: %q", want, out.String())
		}
	}
	if rep.warnings != 0 || rep.refused != 0 {
		t.Errorf("a hint must not change the exit code: %+v", rep)
	}
}

func TestS5TunnelHintIsSilentForOtherOrigins(t *testing.T) {
	for _, origin := range []string{"", "https://bridge.example.com", "https://trycloudflare.com.evil.example", "https://nottrycloudflare.com", "not a url", "https://x.trycloudflare.com.example.org"} {
		var out strings.Builder
		rep := &report{out: &out}
		checkTunnelOrigin(rep, func(k string) string {
			if k == "CIRAK_PUBLIC_ORIGIN" {
				return origin
			}
			return ""
		})
		if out.Len() != 0 {
			t.Errorf("origin %q printed %q", origin, out.String())
		}
	}
}

func TestS5DoctorShowsTheTunnelHintAndTheRotateCommand(t *testing.T) {
	h := newDH(t)
	h.env["CIRAK_PUBLIC_ORIGIN"] = "https://quick-demo.trycloudflare.com"
	h.run("--config", h.f.cfg)
	if !strings.Contains(h.out.String(), "quick-demo.trycloudflare.com") || !strings.Contains(h.out.String(), "cirak connect") {
		t.Errorf("doctor does not show the tunnel hint:\n%s", h.out.String())
	}
	h2 := newDH(t)
	h2.now = time.Now()
	h2.f.write(t, strings.Replace(cleanConfig, "2099-01-01T00:00:00Z", time.Now().Add(10*time.Hour).UTC().Format(time.RFC3339), 1))
	h2.run("--config", h2.f.cfg)
	if !strings.Contains(h2.out.String(), "cirak token rotate") {
		t.Errorf("an expiring token must point at `cirak token rotate`:\n%s", h2.out.String())
	}
	h3 := newDH(t)
	h3.f.write(t, strings.Replace(cleanConfig, "2099-01-01T00:00:00Z", time.Now().Add(-10*time.Hour).UTC().Format(time.RFC3339), 1))
	h3.run("--config", h3.f.cfg)
	if !strings.Contains(h3.out.String(), "cirak token rotate") {
		t.Errorf("a passed deadline must point at `cirak token rotate`:\n%s", h3.out.String())
	}
}
