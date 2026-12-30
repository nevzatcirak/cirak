package egressproxy

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

// A real proxy on a loopback listener, a fake resolver and a fake dialer that connects to a local echo server: the proxy's own network rules run unchanged, and nothing leaves the host.

type env struct {
	addr     string
	mu       sync.Mutex
	resolved []string
	dialed   []netip.AddrPort
	refused  []string
}

func (e *env) dials() int { e.mu.Lock(); defer e.mu.Unlock(); return len(e.dialed) }

func newEnv(t *testing.T, names map[string][]string, mod func(*Config)) *env {
	t.Helper()
	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { echo.Close() })
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	e := &env{}
	cfg := Config{
		Allow: []string{"api.anthropic.com", "platform.claude.com", "github.com"},
		Resolve: func(_ context.Context, host string) ([]netip.Addr, error) {
			e.mu.Lock()
			e.resolved = append(e.resolved, host)
			e.mu.Unlock()
			ips, ok := names[host]
			if !ok {
				return nil, errors.New("no such host")
			}
			var out []netip.Addr
			for _, s := range ips {
				out = append(out, netip.MustParseAddr(s))
			}
			return out, nil
		},
		Dial: func(ctx context.Context, a netip.AddrPort) (net.Conn, error) {
			e.mu.Lock()
			e.dialed = append(e.dialed, a)
			e.mu.Unlock()
			var d net.Dialer
			return d.DialContext(ctx, "tcp", echo.Addr().String())
		},
		OnRefused: func(r string) { e.mu.Lock(); e.refused = append(e.refused, r); e.mu.Unlock() },
	}
	if mod != nil {
		mod(&cfg)
	}
	h, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 2 * time.Second, MaxHeaderBytes: 8 << 10}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { srv.Close() })
	e.addr = ln.Addr().String()
	return e
}

var public = map[string][]string{"api.anthropic.com": {"160.79.104.10"}, "platform.claude.com": {"160.79.104.11"}, "github.com": {"140.82.112.3"}}

// raw sends one request and returns the status line and the connection (for a tunnel).
func (e *env) raw(t *testing.T, req string) (string, net.Conn, *bufio.Reader) {
	t.Helper()
	c, err := net.DialTimeout("tcp", e.addr, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(c, req); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(c)
	line, _ := br.ReadString('\n')
	return strings.TrimSpace(line), c, br
}

func connect(target string) string {
	return "CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n\r\n"
}

func TestAnAllowedNameIsATunnelBothWays(t *testing.T) {
	e := newEnv(t, public, nil)
	line, c, br := e.raw(t, connect("api.anthropic.com:443"))
	if line != "HTTP/1.1 200 Connection Established" {
		t.Fatalf("status %q", line)
	}
	_, _ = br.ReadString('\n') // the blank line
	_, _ = io.WriteString(c, "hello through the tunnel")
	got := make([]byte, len("hello through the tunnel"))
	if _, err := io.ReadFull(br, got); err != nil || string(got) != "hello through the tunnel" {
		t.Fatalf("echo %q %v", got, err)
	}
	if len(e.resolved) != 1 || e.dials() != 1 || e.dialed[0] != netip.MustParseAddrPort("160.79.104.10:443") {
		t.Errorf("resolved %v dialed %v: the proxy dials the address it checked, once, on 443", e.resolved, e.dialed)
	}
}

func TestEverythingElseIsRefusedAndDialsNothing(t *testing.T) {
	cases := []struct {
		name, req string
		status    string
		reason    string
	}{
		{"plain http", "GET http://api.anthropic.com/ HTTP/1.1\r\nHost: api.anthropic.com\r\n\r\n", "405", "method"},
		{"POST", "POST http://api.anthropic.com/ HTTP/1.1\r\nHost: api.anthropic.com\r\nContent-Length: 0\r\n\r\n", "405", "method"},
		{"port 80", connect("api.anthropic.com:80"), "403", "port"},
		{"port 8443", connect("api.anthropic.com:8443"), "403", "port"},
		{"no port", connect("api.anthropic.com"), "403", "port"},
		{"a name not in the list", connect("evil.example:443"), "403", "host"},
		{"a suffix of an allowed name", connect("x.api.anthropic.com:443"), "403", "host"},
		{"a name that ends in an allowed one", connect("evilapi.anthropic.com:443"), "403", "host"},
		{"an allowed name as a prefix", connect("api.anthropic.com.evil.example:443"), "403", "host"},
		{"a trailing dot", connect("api.anthropic.com.:443"), "403", "host"},
		{"upper case", connect("API.anthropic.com:443"), "403", "host"},
		{"a userinfo (the server refuses the Host header before the proxy sees it)", connect("user@api.anthropic.com:443"), "400", ""},
		{"IPv4 literal", connect("160.79.104.10:443"), "403", "host"},
		{"IPv6 literal", connect("[2606:4700::1111]:443"), "403", "host"},
		{"hex literal", connect("0xa04f680a:443"), "403", "host"},
		{"decimal literal", connect("2689788938:443"), "403", "host"},
		{"mixed literal", connect("160.79.104.0xa:443"), "403", "host"},
		{"loopback literal", connect("127.0.0.1:443"), "403", "host"},
		{"empty host", connect(":443"), "403", "host"},
	}
	for _, c := range cases {
		e := newEnv(t, public, nil)
		line, _, _ := e.raw(t, c.req)
		if !strings.Contains(line, " "+c.status+" ") {
			t.Errorf("%s: %q, want %s", c.name, line, c.status)
		}
		if e.dials() != 0 || len(e.resolved) != 0 {
			t.Errorf("%s: resolved %v dialed %v", c.name, e.resolved, e.dialed)
		}
		if c.reason != "" && (len(e.refused) != 1 || e.refused[0] != c.reason) {
			t.Errorf("%s: refused %v, want %s", c.name, e.refused, c.reason)
		}
	}
}

// A name that resolves anywhere inside is refused whole, whatever else it resolves to, and the dialer is never called.
func TestAnAddressOutsideTheRangeRefusesTheWholeName(t *testing.T) {
	for _, bad := range []string{"127.0.0.1", "10.1.2.3", "172.16.0.1", "192.168.1.1", "169.254.169.254", "100.64.0.1", "0.0.0.0", "224.0.0.1", "240.0.0.1", "192.0.2.1", "198.18.0.1",
		"::1", "::", "fe80::1", "fc00::1", "fd12::1", "ff02::1", "::ffff:10.0.0.1", "::ffff:127.0.0.1", "::ffff:169.254.169.254", "2002:0a00:0001::1", "2001:0:4136:e378::1", "64:ff9b::a00:1", "2001:db8::1"} {
		names := map[string][]string{"api.anthropic.com": {bad}}
		e := newEnv(t, names, nil)
		line, _, _ := e.raw(t, connect("api.anthropic.com:443"))
		if !strings.Contains(line, " 403 ") || e.dials() != 0 {
			t.Errorf("%s: %q, dialed %v", bad, line, e.dialed)
		}
		mixed := newEnv(t, map[string][]string{"api.anthropic.com": {"160.79.104.10", bad}}, nil)
		line, _, _ = mixed.raw(t, connect("api.anthropic.com:443"))
		if !strings.Contains(line, " 403 ") || mixed.dials() != 0 {
			t.Errorf("public and %s: %q, dialed %v", bad, line, mixed.dialed)
		}
	}
}

func TestPublicAcceptsOrdinaryUnicastAndNothingElse(t *testing.T) {
	for _, ok := range []string{"160.79.104.10", "140.82.112.3", "8.8.8.8", "1.1.1.1", "2606:4700:4700::1111", "2a00:1450:4001::200e", "::ffff:8.8.8.8"} {
		if !Public(netip.MustParseAddr(ok)) {
			t.Errorf("%s refused", ok)
		}
	}
	if Public(netip.Addr{}) {
		t.Error("the zero address is public")
	}
}

func TestAResolveFailureOrNoAddressIsABadGatewayAndDialsNothing(t *testing.T) {
	e := newEnv(t, map[string][]string{}, nil) // the name is allowed but unknown to the resolver
	if line, _, _ := e.raw(t, connect("api.anthropic.com:443")); !strings.Contains(line, " 502 ") || e.dials() != 0 {
		t.Errorf("%q", line)
	}
	e = newEnv(t, map[string][]string{"api.anthropic.com": {}}, nil)
	if line, _, _ := e.raw(t, connect("api.anthropic.com:443")); !strings.Contains(line, " 502 ") || e.dials() != 0 {
		t.Errorf("no address: %q", line)
	}
}

func TestTheTunnelLimitAndTheIdleTimeout(t *testing.T) {
	e := newEnv(t, public, func(c *Config) { c.MaxConns = 1; c.Idle = 200 * time.Millisecond })
	line, c1, br := e.raw(t, connect("api.anthropic.com:443"))
	if !strings.Contains(line, " 200 ") {
		t.Fatal(line)
	}
	if line, _, _ := e.raw(t, connect("github.com:443")); !strings.Contains(line, " 503 ") {
		t.Errorf("second tunnel: %q", line)
	}
	// idle: no byte for longer than Idle closes the tunnel
	_ = c1.SetDeadline(time.Now().Add(3 * time.Second))
	_, _ = br.ReadString('\n')
	if _, err := br.ReadByte(); err == nil {
		t.Error("an idle tunnel stayed open")
	}
	// the slot is free again
	deadline := time.Now().Add(2 * time.Second)
	for {
		line, _, _ := e.raw(t, connect("github.com:443"))
		if strings.Contains(line, " 200 ") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the slot did not come back: %q", line)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestParseAllowIsStrictAboutEveryName(t *testing.T) {
	good, err := ParseAllow([]byte("api.anthropic.com\nplatform.claude.com\n\n"))
	if err != nil || len(good) != 2 {
		t.Fatalf("%v %v", good, err)
	}
	for _, bad := range []string{"", "\n", "API.anthropic.com\n", "*.anthropic.com\n", "anthropic\n", "api.anthropic.com:443\n", "https://api.anthropic.com\n", "1.2.3.4\n", "[::1]\n", "0x7f.1\n",
		"2689788938\n", "a.b.c.4294967295\n", "api.anthropic.com\napi.anthropic.com\n", "api.anthropic.com \n", "api..anthropic.com\n", "-a.example.com\n", "api.anthropic.com.\n", "a b.example\n"} {
		if _, err := ParseAllow([]byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	var many strings.Builder
	for i := 0; i < 300; i++ {
		many.WriteString("h" + strings.Repeat("a", i%5) + string(rune('a'+i%26)) + string(rune('a'+(i/26)%26)) + ".example.com\n")
	}
	if _, err := ParseAllow([]byte(many.String())); err == nil {
		t.Error("accepted more than 256 names")
	}
	if _, err := New(Config{}); err == nil {
		t.Error("an empty allow list is a proxy")
	}
}

// The handler does not lean on ParseAllow: a Config built in code with an address in its list still never tunnels to an address literal.
func TestAnAddressLiteralInTheConfigIsStillRefusedByTheHandler(t *testing.T) {
	e := newEnv(t, map[string][]string{"160.79.104.10": {"160.79.104.10"}}, func(c *Config) { c.Allow = []string{"160.79.104.10", "0xa04f680a"} })
	for _, target := range []string{"160.79.104.10:443", "0xa04f680a:443"} {
		if line, _, _ := e.raw(t, connect(target)); !strings.Contains(line, " 403 ") {
			t.Errorf("%s: %q", target, line)
		}
	}
	if e.dials() != 0 || len(e.resolved) != 0 {
		t.Fatalf("resolved %v dialed %v", e.resolved, e.dialed)
	}
}

// EGRESS-CLAUDE review (B P3-1, C P3-1): the reserved IPv6 ranges that were not on the list, each with an address inside it.
func TestTheReservedIPv6RangesThatWereMissingAreRefused(t *testing.T) {
	for _, bad := range []string{"::2", "::102:304", "::ffff:0:1:2", "::ffff:0:a00:1", "64:ff9b:1::1", "64:ff9b:1:ffff::1", "fec0::1", "feff:ffff::1", "3fff::1", "3fff:fff:ffff::1"} {
		if Public(netip.MustParseAddr(bad)) {
			t.Errorf("%s is public", bad)
		}
	}
}

// B/C P3-2: an IPv4-mapped address is judged as its IPv4 form. Without the Unmap the mapped CGNAT, documentation and benchmark addresses below would pass every other rule.
func TestAnIPv4MappedAddressIsJudgedAsItsIPv4Form(t *testing.T) {
	for _, bad := range []string{"::ffff:100.100.100.200", "::ffff:100.64.0.1", "::ffff:192.0.2.1", "::ffff:198.18.0.1"} {
		if Public(netip.MustParseAddr(bad)) {
			t.Errorf("%s is public", bad)
		}
	}
}

// The allow list's environment form: comma-separated, the same checks as the file's lines, an empty list refused.
func TestTheAllowListReadsFromItsEnvironmentForm(t *testing.T) {
	got, err := ParseAllowEnv("api.anthropic.com,platform.claude.com")
	if err != nil || len(got) != 2 || got[0] != "api.anthropic.com" || got[1] != "platform.claude.com" {
		t.Fatalf("%v %v", got, err)
	}
	for _, bad := range []string{"", ",", "Api.anthropic.com", "10.0.0.1", "*.anthropic.com", "a.example,a.example", "a.example,,b.example/x"} {
		if _, err := ParseAllowEnv(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// D195 (3) (task #2603, DQ-K8S-5): a proxy given a password serves only the workspace that holds it. Every request without the exact credential is answered 407 and nothing
// is resolved or dialled: a workspace that reaches another workspace's proxy on the network still cannot use its allow list.
func TestAProxyWithAPasswordServesOnlyTheWorkspaceThatHoldsIt(t *testing.T) {
	pw := strings.Repeat("ab", 32)
	e := newEnv(t, public, func(c *Config) { c.Password = pw })
	basic := func(user, pass string) string {
		return "Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass)) + "\r\n"
	}
	req := func(extra string) string {
		return "CONNECT api.anthropic.com:443 HTTP/1.1\r\nHost: api.anthropic.com:443\r\n" + extra + "\r\n"
	}
	for name, extra := range map[string]string{
		"no credential":       "",
		"another password":    basic("cirak", strings.Repeat("cd", 32)),
		"a prefix of it":      basic("cirak", pw[:63]),
		"another user":        basic("root", pw),
		"not basic":           "Proxy-Authorization: Bearer " + pw + "\r\n",
		"basic not in base64": "Proxy-Authorization: Basic cirak:" + pw + "\r\n",
		"the password twice":  basic("cirak", pw+pw),
		"a plain GET with it": "",
	} {
		r := req(extra)
		if name == "a plain GET with it" {
			r = "GET http://api.anthropic.com/ HTTP/1.1\r\nHost: api.anthropic.com\r\n" + basic("cirak", "x") + "\r\n"
		}
		if line, _, _ := e.raw(t, r); !strings.HasPrefix(line, "HTTP/1.1 407") {
			t.Errorf("%s: %q", name, line)
		}
	}
	if len(e.resolved) != 0 || e.dials() != 0 {
		t.Fatalf("a request without the credential resolved %v or dialled %d", e.resolved, e.dials())
	}
	if line, _, _ := e.raw(t, req(basic("cirak", pw))); line != "HTTP/1.1 200 Connection Established" {
		t.Errorf("the workspace's own credential: %q", line)
	}
	// the other refusals still hold behind the credential
	if line, _, _ := e.raw(t, "CONNECT evil.example:443 HTTP/1.1\r\nHost: evil.example:443\r\n"+basic("cirak", pw)+"\r\n"); !strings.HasPrefix(line, "HTTP/1.1 403") {
		t.Errorf("a name not in the list with the credential: %q", line)
	}
	if _, err := New(Config{Allow: []string{"github.com"}, Password: "short"}); err == nil {
		t.Error("a short password accepted")
	}
}
