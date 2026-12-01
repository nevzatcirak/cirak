package main

import (
	"reflect"
	"testing"
)

// ADR-029 S4 (section 2.C): the tunnel hostname is parsed from cloudflared's output as UNTRUSTED data. Only the
// exact pattern ^https://[a-z0-9-]+\.trycloudflare\.com$ is accepted, as one whole token; everything else is
// discarded.

func TestParseQuickTunnelHostAcceptsOnlyTheExactPattern(t *testing.T) {
	good := map[string]string{
		"https://abc-def-123.trycloudflare.com": "abc-def-123.trycloudflare.com",
		"https://a.trycloudflare.com":           "a.trycloudflare.com",
		"https://0-9-z.trycloudflare.com":       "0-9-z.trycloudflare.com",
	}
	for in, want := range good {
		got, ok := parseQuickTunnelHost(in)
		if !ok || got != want {
			t.Errorf("parseQuickTunnelHost(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	bad := []string{
		"", "abc.trycloudflare.com", "http://abc.trycloudflare.com",
		"https://ABC.trycloudflare.com", "https://abc.TRYCLOUDFLARE.com", "HTTPS://abc.trycloudflare.com",
		"https://abc.trycloudflare.com/", "https://abc.trycloudflare.com/x", "https://abc.trycloudflare.com/tunnel",
		"https://abc.trycloudflare.com:443", "https://abc.trycloudflare.com:8080",
		"https://user@abc.trycloudflare.com", "https://user:pw@abc.trycloudflare.com",
		"https://abc.trycloudflare.com@evil.example", "https://evil.example@abc.trycloudflare.com",
		"https://abc.trycloudflare.com.evil.example", "https://evil.example/abc.trycloudflare.com",
		"https://evil-trycloudflare.com", "https://trycloudflare.com", "https://.trycloudflare.com",
		"https://a.b.trycloudflare.com", "https://abc.trycloudflare.co", "https://abc.trycloudflare.com.",
		"https://abc.trycloudflare.com?x=1", "https://abc.trycloudflare.com#frag",
		"https://abc.trycloudflare.com\n", "https://abc.trycloudflare.com ", " https://abc.trycloudflare.com",
		"https://abc.trycloudflare.com\x00", "https://\u0430bc.trycloudflare.com", // a Cyrillic a
		"https://abc_def.trycloudflare.com", "https://abc.trycloudflare.com\\evil",
		// cloudflared's own API endpoint is not a tunnel
		"https://api.trycloudflare.com",
	}
	for _, in := range bad {
		if got, ok := parseQuickTunnelHost(in); ok {
			t.Errorf("parseQuickTunnelHost(%q) accepted %q", in, got)
		}
	}
}

func TestTunnelHostsInARealisticBanner(t *testing.T) {
	lines := []string{
		`2026-12-01T10:00:00Z INF Thank you for trying Cloudflare Tunnel. Doing so, without a Cloudflare account, is a quick way to experiment and try it out.`,
		`2026-12-01T10:00:00Z INF Requesting new quick Tunnel on trycloudflare.com...`,
		`2026-12-01T10:00:01Z ERR Post "https://api.trycloudflare.com/tunnel": dial tcp: lookup api.trycloudflare.com: no such host`,
		`2026-12-01T10:00:02Z INF +--------------------------------------------------------------------------------------------+`,
		`2026-12-01T10:00:02Z INF |  Your quick Tunnel has been created! Visit it at (it may take some time to be reachable):  |`,
		`2026-12-01T10:00:02Z INF |  https://random-words-here.trycloudflare.com                                               |`,
		`2026-12-01T10:00:02Z INF +--------------------------------------------------------------------------------------------+`,
	}
	var all []string
	for _, l := range lines {
		all = append(all, tunnelHostsIn(l)...)
	}
	if !reflect.DeepEqual(all, []string{"random-words-here.trycloudflare.com"}) {
		t.Fatalf("hosts = %q", all)
	}
}

func TestTunnelHostsInDiscardsEveryNonPatternForm(t *testing.T) {
	for _, l := range []string{
		`INF |  https://evil.example/https://abc.trycloudflare.com  |`,
		`INF {"url":"https://abc.trycloudflare.com"}`,
		`INF "https://abc.trycloudflare.com"`,
		`INF https://abc.trycloudflare.com/ is up`,
		`INF https://abc.trycloudflare.com:443 is up`,
		`INF https://user@abc.trycloudflare.com`,
		`INF https://ABC.trycloudflare.com`,
		`INF https://abc.trycloudflare.com.evil.example`,
		`INF https://api.trycloudflare.com`,
	} {
		if got := tunnelHostsIn(l); len(got) != 0 {
			t.Errorf("line %q yielded %q", l, got)
		}
	}
}

func TestTunnelHostsInReturnsEveryDistinctHostOnce(t *testing.T) {
	got := tunnelHostsIn(`| https://one.trycloudflare.com | https://two.trycloudflare.com | https://one.trycloudflare.com |`)
	if !reflect.DeepEqual(got, []string{"one.trycloudflare.com", "two.trycloudflare.com"}) {
		t.Fatalf("hosts = %q", got)
	}
}
