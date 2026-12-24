package workspace

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// ADR-038 A5 (task #1734, revised by task #1760 after the reviews #1748 and #1749): a docs-only PROPOSED amendment, a host per workspace for VS Code and for opened ports. The record is
// text, so this test pins what the reviews made it say: the decisions D112, D113 and D114 are recorded (not changed), the login's two hops are bound (the return path is signed or rechecked,
// a ticket and a cookie cannot stand for each other, both routes need a top-level navigation), the shared parent's preconditions, the live connections that end, the public port's name and its
// question, and that the lines the text cites are the lines of the code.

const (
	a5Rel   = "docs/adr/ADR-038-A5-a-host-per-workspace.md"
	adr31   = "docs/adr/ADR-031-remote-operator-console.md"
	adr38   = "docs/adr/ADR-038-workspace-providers.md"
	a5Heads = "## 0. Summary|## 1. Names|## 2. Cookies and origins|## 3. The way in|## 4. Opening and closing|## 5. Public|## 6. VS Code on its own host|## 7. What the maintainer does once|## 8. Threats, slices, tests and live probes|## 9. Decisions recorded|## 10. Alternatives considered|## 11. Limitations and UNVERIFIED"
)

func a5Read(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile("../../" + rel)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func a5Need(t *testing.T, where, s string, words ...string) {
	t.Helper()
	flat := strings.Join(strings.Fields(s), " ")
	for _, w := range words {
		if !strings.Contains(flat, strings.Join(strings.Fields(w), " ")) {
			t.Errorf("%s lacks %q", where, w)
		}
	}
}

func a5Section(t *testing.T, s, heading string) string {
	t.Helper()
	i := strings.Index(s, "\n"+heading)
	if i < 0 {
		t.Fatalf("no section %q", heading)
	}
	rest := s[i+1:]
	if j := strings.Index(rest[3:], "\n## "); j >= 0 {
		rest = rest[:j+3]
	}
	return rest
}

func TestA5HasItsSectionsOnceAndInOrder(t *testing.T) {
	a5 := a5Read(t, a5Rel)
	last := -1
	for _, h := range strings.Split(a5Heads, "|") {
		if n := strings.Count(a5, "\n"+h); n != 1 {
			t.Errorf("heading %q appears %d times", h, n)
		}
		i := strings.Index(a5, "\n"+h)
		if i < last {
			t.Errorf("heading %q is out of order", h)
		}
		last = i
	}
	a5Need(t, "A5's status", a5, "**PROPOSED**", "task #1760", "the status stays PROPOSED, D12")
}

func TestA5RecordsTheDecisionsAndDoesNotReopenThem(t *testing.T) {
	a5 := a5Read(t, a5Rel)
	nine := a5Section(t, a5, "## 9. Decisions recorded")
	a5Need(t, "section 9", nine, "**D112**", "`ws.nevzatcirak.com` first", "looked at again before the public ports (PT11) are switched on", "one public port in the whole Bridge",
		"**D113**", "Chat may open a private port", "Chat never makes a port public", "**D114**", "DQ-P4: keep-alive on the gate's hop to a port", "keep-alive stays off (D96)", "DQ-P6 (new")
	for _, stale := range []string{"DQ-P1 a separate registrable domain for workspaces", "(recommended: yes)", "pub-<port>--<label>"} {
		if strings.Contains(a5, stale) {
			t.Errorf("A5 still says %q", stale)
		}
	}
	// the open questions are exactly two
	if n := len(regexp.MustCompile(`(?m)^- \*\*DQ-P[0-9]+`).FindAllString(nine, -1)); n != 2 {
		t.Errorf("section 9 lists %d open DESIGN-QUESTIONs, want 2 (DQ-P4 and DQ-P6)", n)
	}
	a5Need(t, "ADR-031 section 13", a5Read(t, adr31), "D112: it is `ws.nevzatcirak.com`", "D113 (Chat opens private ports only)", "DQ-P6")
}

func TestA5BindsTheLoginsTwoHops(t *testing.T) {
	a5 := a5Read(t, a5Rel)
	login := a5Section(t, a5, "## 2. Cookies and origins")
	a5Need(t, "2.2", login,
		`"n":<path>`, "The rule runs when the ticket is minted **and again** when it is redeemed", "`//evil`, `/\\evil`, `https://evil`", "becomes `/`", "at most 512 bytes",
		`"t":"ticket"`, `"t":"cookie"`, "derived from one key file", "k_ticket", "k_cookie", "strict and closed", "a ticket presented as a cookie fails twice",
		"`Sec-Fetch-Mode: navigate`", "`Sec-Fetch-Dest: document`", "only for a top-level navigation", "(otherwise `403`)", "a request without Fetch Metadata is refused", "10 tickets a minute per operator",
		"30 redemptions a minute per host", "expired entries removed on every insert", "removal of an identity", "An unsigned `n`")
	a5Need(t, "ADR-031 section 13", a5Read(t, adr31), "for a top-level navigation only", "signed and typed", "the path rule runs again at redemption", "`Sec-Fetch-Dest: document`")
}

func TestA5StatesTheSharedParentsPreconditionsAndTheTokenDefault(t *testing.T) {
	a5 := a5Read(t, a5Rel)
	a5Need(t, "2.5", a5Section(t, a5, "## 2. Cookies and origins"), "`Domain=nevzatcirak.com`", "cookie bomb", "`__Host-` named", "`console.ws_console_cookies`", "`host_prefixed`", "`GET /ws-ticket` **refuses**", "`cirak config check` **refuses** `console.ws_domain` unless `console.ws_console_cookies`",
		"no public port until the maintainer has looked at DQ-P1 again", "Residuals under D112")
	a5Need(t, "7.2", a5Section(t, a5, "## 7. What the maintainer does once"), "**The default is therefore a sub-zone:**", "`CNAME _acme-challenge", "a zone-wide token is the **third** choice", "`..._FILE`",
		"`--cookie-name=__Host-cirak-console`")
}

func TestA5EndsLiveConnectionsAndNamesThePublicPortsRisk(t *testing.T) {
	a5 := a5Read(t, a5Rel)
	a5Need(t, "section 4", a5Section(t, a5, "## 4. Opening and closing"), "each close that port's forwarder socket and every connection that was accepted on it", "relay exec", "is for **new** connections only",
		"by=mcp:*", "Open it?", "**same-origin POST**", "The residual, stated", "`siblings`", "the same label and no other", "`[A-Za-z0-9:_.-]{1,64}`", "one function")
	a5Need(t, "section 5", a5Section(t, a5, "## 5. Public"), "`127.0.0.1:8080`", "`--auth none`", "`127.0.0.1:4096`", "#1745", "`/run/secrets/*`", "DQ-P6", "(a) a public port is refused while", "(b) public is available only",
		"(c) code-server listens on a Unix socket", "pub--<token>.<ws domain>", "does not carry the workspace's label", "the right-most `X-Forwarded-For`", "behind a CDN")
	a5Need(t, "8.2", a5Section(t, a5, "## 8. Threats, slices, tests and live probes"), "PT12", "the volume must be rebuilt and re-pinned", "keeps the code-server start on first connection (task #1742) for 8080 alone",
		"the single writer function", "TP20", "P13 a script on a workspace host", "P14 the names of the cookies", "P15 a script on a workspace host that sets a")
}

// every line the record cites is the line of the code it names
func TestA5CitesTheRealLines(t *testing.T) {
	line := func(rel string, n int) string {
		b, err := os.ReadFile("../../" + rel)
		if err != nil {
			t.Fatal(err)
		}
		ls := strings.Split(string(b), "\n")
		if n < 1 || n > len(ls) {
			t.Fatalf("%s has no line %d", rel, n)
		}
		return ls[n-1]
	}
	for _, c := range []struct {
		rel  string
		n    int
		want string
	}{
		{"internal/workspace/wsrun/relay.go", 50, "cannot reach the port"},
		{"internal/workspace/wsrun/relay.go", 16, "RelayPorts"},
		{"internal/workspace/docker/provider.go", 543, "closeForwarder"},
		{"internal/workspace/docker/provider.go", 833, "func (p *Provider) closeForwarder"},
		{"internal/workspace/docker/upstream.go", 282, "relayConn) Close"},
		{"internal/console/codegate.go", 27, "codeRouteTemplate"},
		{"internal/console/codegate.go", 96, "DisableKeepAlives"},
		{"internal/console/codegate.go", 344, "RecordTargets"},
		{"internal/workspace/docker/forwarder_linux.go", 46, "func ListenForwarderAs"},
		{"internal/workspace/docker/body.go", 71, "func BuildBody"},
	} {
		if got := line(c.rel, c.n); !strings.Contains(got, c.want) {
			t.Errorf("%s:%d is %q, A5 cites it for %q", c.rel, c.n, strings.TrimSpace(got), c.want)
		}
	}
	// the mounts A5 lists are the ones BuildBody makes between the cited lines
	var body []string
	b, _ := os.ReadFile("../../internal/workspace/docker/body.go")
	ls := strings.Split(string(b), "\n")
	body = ls[70:86]
	all := strings.Join(body, "\n")
	for _, want := range []string{`"work"`, `"claude"`, "settings.json", "/run/secrets/opencode", "AppsMount"} {
		if !strings.Contains(all, want) {
			t.Errorf("body.go:71-86 has no %s, A5 says it mounts it", want)
		}
	}
	// and the text really cites them under those numbers
	a5Need(t, "A5", a5Read(t, a5Rel), "`internal/workspace/wsrun/relay.go:50`", "`internal/workspace/docker/provider.go:543` and `:833`", "`upstream.go:282`", "(`codegate.go:344`)", "`internal/workspace/docker/body.go:71-86`")
	a5Need(t, "ADR-038 pointer", a5Read(t, adr38), "Amended by [ADR-038 A5]")
}
