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
		"30 redemptions a minute per host", "expired entries removed on every insert", "removal of an identity", "An unsigned `n`", "in any case (`%0D` too)", "A connection that is already open is closed at the cookie's `exp`")
	a5Need(t, "ADR-031 section 13", a5Read(t, adr31), "for a top-level navigation only", "signed and typed", "the path rule runs again at redemption", "`Sec-Fetch-Dest: document`")
}

func TestA5StatesTheSharedParentsPreconditionsAndTheTokenDefault(t *testing.T) {
	a5 := a5Read(t, a5Rel)
	a5Need(t, "2.5", a5Section(t, a5, "## 2. Cookies and origins"), "`Domain=nevzatcirak.com`", "cookie bomb", "`__Host-` named", "`console.ws_console_cookies`", "`host_prefixed`", "`GET /ws-ticket` **does not refuse but notices**", "login denial of service", "`cirak config check` **refuses** `console.ws_domain` unless `console.ws_console_cookies`", "`shared_parent_accepted`", "a plain `1` is refused there",
		"no public port until the maintainer has looked at DQ-P1 again", "Residuals under D112", "whether a page below a private suffix may still set a cookie")
	a5Need(t, "7.2", a5Section(t, a5, "## 7. What the maintainer does once"), "**The default is therefore a sub-zone:**", "`CNAME _acme-challenge", "a zone-wide token is the **third** choice", "`..._FILE`",
		"`--cookie-name=__Host-cirak-console`")
}

func TestA5EndsLiveConnectionsAndNamesThePublicPortsRisk(t *testing.T) {
	a5 := a5Read(t, a5Rel)
	a5Need(t, "section 4", a5Section(t, a5, "## 4. Opening and closing"), "each close that port's forwarder socket and every connection that was accepted on it", "relay exec", "is for **new** connections only",
		"by=mcp:*", "Open it?", "No tool has a public form, so Chat can never make a port public", "Closing removes the port's entry from the record", "An `open` of a port that is already open is a no-op", "frame-ancestors 'none'", "`X-Frame-Options: DENY`", "**same-origin POST**", "The residual, stated", "`siblings`", "the same label and no other", "`[A-Za-z0-9:_.-]{1,64}`", "one function")
	a5Need(t, "section 5", a5Section(t, a5, "## 5. Public"), "`127.0.0.1:8080`", "`--auth none`", "`127.0.0.1:4096`", "#1745", "`/run/secrets/*`", "DQ-P6", "(a) a public port is refused while", "(b) public is available only",
		"(c) code-server listens on a Unix socket", "pub--<token>.<ws domain>", "does not carry the workspace's label", "the right-most `X-Forwarded-For`", "behind a CDN")
	a5Need(t, "8.2", a5Section(t, a5, "## 8. Threats, slices, tests and live probes"), "PT12", "the volume must be rebuilt and re-pinned", "keeps the code-server start on first connection (task #1742) for 8080 alone",
		"the single writer function", "TP20", "P13 a script on a workspace host", "P14 the names of the cookies", "P15 a script on a workspace host that sets a")
}

// every line the record cites is a line of the code it names, or near it: a cited line must hold its symbol within a few lines of where the text says (a shift of the file by a few lines does
// not turn main red; a symbol that is gone or has moved far does), and what the text cites by NAME must exist by that name (task #1780, after a shift of provider.go).
func TestA5CitesTheRealLines(t *testing.T) {
	file := func(rel string) []string {
		b, err := os.ReadFile("../../" + rel)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(string(b), "\n")
	}
	near := func(rel string, cited int, sym string, tol int) {
		t.Helper()
		ls := file(rel)
		for i, l := range ls {
			if strings.Contains(l, sym) && i+1 >= cited-tol && i+1 <= cited+tol {
				return
			}
		}
		t.Errorf("%s: no %q within %d lines of line %d, where A5 cites it", rel, sym, tol, cited)
	}
	for _, c := range []struct {
		rel string
		n   int
		sym string
		tol int
	}{
		{"internal/workspace/wsrun/relay.go", 50, "cannot reach the port", 25},
		{"internal/workspace/wsrun/relay.go", 16, "RelayPorts", 25},
		{"internal/workspace/docker/upstream.go", 282, "relayConn) Close", 40},
		{"internal/console/codegate.go", 27, "codeRouteTemplate", 25},
		{"internal/console/codegate.go", 96, "DisableKeepAlives", 25},
		{"internal/console/codegate.go", 344, "RecordTargets", 25},
		{"internal/workspace/docker/forwarder_linux.go", 46, "func ListenForwarderAs", 25},
		{"internal/workspace/docker/body.go", 71, "func BuildBody", 25},
	} {
		near(c.rel, c.n, c.sym, c.tol)
	}
	// cited by name: Provider.Stop calls closeForwarder, and closeForwarder exists
	prov := strings.Join(file("internal/workspace/docker/provider.go"), "\n")
	i := strings.Index(prov, "func (p *Provider) Stop(")
	if i < 0 {
		t.Fatal("no Provider.Stop")
	}
	body := prov[i:]
	if j := strings.Index(body[1:], "\nfunc "); j >= 0 {
		body = body[:j+1]
	}
	if !strings.Contains(body, "closeForwarder(") {
		t.Error("Provider.Stop no longer calls closeForwarder, which A5 says it does")
	}
	if !strings.Contains(prov, "func (p *Provider) closeForwarder(") {
		t.Error("no closeForwarder")
	}
	// the mounts A5 lists are the ones BuildBody makes
	all := strings.Join(file("internal/workspace/docker/body.go"), "\n")
	for _, want := range []string{`"work"`, `"claude"`, "settings.json", "/run/secrets/opencode", "AppsMount"} {
		if !strings.Contains(all, want) {
			t.Errorf("body.go has no %s, A5 says BuildBody mounts it", want)
		}
	}
	// and the text really cites them: the lines that are cited by number, and the ones that are cited by name
	a5 := a5Read(t, a5Rel)
	a5Need(t, "A5", a5, "`internal/workspace/wsrun/relay.go:50`", "`Provider.Stop` calls `closeForwarder`", "cited by name", "`upstream.go:282`", "(`codegate.go:344`)", "`internal/workspace/docker/body.go:71-86`")
	for _, stale := range []string{"provider.go:543", "provider.go:833"} {
		if strings.Contains(a5, stale) {
			t.Errorf("A5 still cites %s by number", stale)
		}
	}
	a5Need(t, "ADR-038 pointer", a5Read(t, adr38), "Amended by [ADR-038 A5]")
}
