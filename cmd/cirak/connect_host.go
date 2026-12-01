package main

import (
	"regexp"
	"strings"
)

// ADR-029 S4 (section 2.C): cloudflared's output is UNTRUSTED data. The only thing taken from it is a quick-tunnel
// hostname, and only when one whole token matches the exact pattern ^https://[a-z0-9-]+\.trycloudflare\.com$.
// A look-alike, a path, a port, an upper-case form, a userinfo form or a trailing character is discarded, never
// repaired. The label "api" is cloudflared's own endpoint (it appears in its error lines) and is not a tunnel.
var quickTunnelHostPattern = regexp.MustCompile(`^https://([a-z0-9-]+)\.trycloudflare\.com$`)

// parseQuickTunnelHost accepts one token and returns the hostname (without the scheme) when it matches exactly.
func parseQuickTunnelHost(token string) (string, bool) {
	m := quickTunnelHostPattern.FindStringSubmatch(token)
	if m == nil || m[1] == "api" {
		return "", false
	}
	return m[1] + ".trycloudflare.com", true
}

// tunnelHostsIn returns the distinct valid hostnames of one output line, in order. A line is split on white space
// and on the box-drawing bar of cloudflared's banner; each piece must match as a whole, so a URL inside a quoted
// string, a log field or a longer token is not found.
func tunnelHostsIn(line string) []string {
	var hosts []string
	seen := map[string]bool{}
	for _, tok := range strings.FieldsFunc(line, func(r rune) bool { return r == '|' || r == ' ' || r == '\t' || r == '\r' || r == '\n' }) {
		if host, ok := parseQuickTunnelHost(tok); ok && !seen[host] {
			seen[host] = true
			hosts = append(hosts, host)
		}
	}
	return hosts
}
