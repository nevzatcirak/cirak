package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

// ADR-038 Q6 (c) (D67), slice H1's check: the OpenCode server of host mode must not run as the Bridge's own user. `cirak doctor` and `cirak status` read the
// kernel's TCP tables (/proc/net/tcp and tcp6: the uid column of the socket that listens) and say, read-only, whether the server at harness.opencode.url
// listens under the Bridge's uid. It is a warning, not a refusal (H1 is not shipped, and a remote or containerised server cannot be seen from here).

const tcpHeader = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"

// tcpLine is one row of /proc/net/tcp or tcp6.
func tcpLine(n int, local, state string, uid uint32) string {
	return fmt.Sprintf("   %d: %s 00000000:0000 %s 00000000:00000000 00:00000000 00000000  %d        0 %d 1 0000000000000000 100 0 0 10 0\n", n, local, state, uid, 20000+n)
}

func netFor(tcp, tcp6 string) func(string) ([]byte, error) {
	return func(name string) ([]byte, error) {
		switch name {
		case "tcp":
			return []byte(tcpHeader + tcp), nil
		case "tcp6":
			return []byte(tcpHeader + tcp6), nil
		}
		return nil, errors.New("no such table")
	}
}

const (
	lo4       = "0100007F:1000"                         // 127.0.0.1:4096
	any4      = "00000000:1000"                         // 0.0.0.0:4096
	lo6       = "00000000000000000000000001000000:1000" // [::1]:4096
	any6      = "00000000000000000000000000000000:1000" // [::]:4096
	otherPort = "0100007F:1F90"                         // 127.0.0.1:8080
)

func TestOpenCodeUserFinding(t *testing.T) {
	const bridge = 1000
	cases := []struct {
		name  string
		url   string
		tcp   string
		want  string // a substring of the finding
		level string // "warn", "ok"
	}{
		{"loopback listener under the Bridge's uid", "http://127.0.0.1:4096", tcpLine(0, lo4, "0A", bridge), "runs as the Bridge's own user (uid 1000)", "warn"},
		{"loopback listener under another uid", "http://127.0.0.1:4096", tcpLine(0, lo4, "0A", 1002), "runs as uid 1002, not the Bridge's own user", "ok"},
		{"a wildcard listener under the Bridge's uid", "http://127.0.0.1:4096", tcpLine(0, any4, "0A", bridge), "runs as the Bridge's own user", "warn"},
		{"localhost is checked on both families (v6 under the Bridge)", "http://localhost:4096", tcpLine(0, lo4, "0A", 1002), "runs as the Bridge's own user", "warn"},
		{"an IPv6 loopback listener under the Bridge's uid", "http://[::1]:4096", "", "runs as the Bridge's own user", "warn"},
		{"an IPv6 wildcard listener under another uid", "http://[::1]:4096", "", "runs as uid 1002", "ok"},
		{"a connection that is not listening is not the server", "http://127.0.0.1:4096", tcpLine(0, lo4, "06", bridge) + tcpLine(1, lo4, "01", bridge), "no listening socket", "ok"},
		{"another port is not the server", "http://127.0.0.1:4096", tcpLine(0, otherPort, "0A", bridge), "no listening socket", "ok"},
		{"nothing listens", "http://127.0.0.1:4096", "", "no listening socket", "ok"},
		{"two listeners, one of them the Bridge's (a reused port)", "http://127.0.0.1:4096", tcpLine(0, lo4, "0A", 1002) + tcpLine(1, lo4, "0A", bridge), "runs as the Bridge's own user", "warn"},
		{"a non-loopback server is not checked from here", "http://203.0.113.5:4096", tcpLine(0, any4, "0A", bridge), "not a loopback address", "ok"},
		{"https without a port is 443", "https://127.0.0.1", tcpLine(0, "0100007F:01BB", "0A", bridge), "runs as the Bridge's own user", "warn"},
		{"https without a port is not 80", "https://127.0.0.1", tcpLine(0, "0100007F:0050", "0A", bridge), "no listening socket", "ok"},
		{"http without a port is 80", "http://127.0.0.1", tcpLine(0, "0100007F:0050", "0A", bridge), "runs as the Bridge's own user", "warn"},
		{"another port of the same address is not the server (the port is compared)", "http://127.0.0.1:4096", tcpLine(0, "0100007F:1001", "0A", bridge), "no listening socket", "ok"},
		{"no port means the default 80 of the scheme, not 4096", "http://127.0.0.1", tcpLine(0, lo4, "0A", bridge), "no listening socket", "ok"},
	}
	for _, tc := range cases {
		tcp6 := ""
		switch tc.name {
		case "localhost is checked on both families (v6 under the Bridge)":
			tcp6 = tcpLine(0, lo6, "0A", bridge)
		case "an IPv6 loopback listener under the Bridge's uid":
			tcp6 = tcpLine(0, lo6, "0A", bridge)
		case "an IPv6 wildcard listener under another uid":
			tcp6 = tcpLine(0, any6, "0A", 1002)
		}
		level, msg := openCodeUserFinding(tc.url, bridge, netFor(tc.tcp, tcp6))
		if level != tc.level || !strings.Contains(msg, tc.want) {
			t.Errorf("%s: %s %q, want %s with %q", tc.name, level, msg, tc.level, tc.want)
		}
		if tc.level == "warn" && !strings.Contains(msg, "docs/deploy/OPENCODE-SEPARATE-USER.md") {
			t.Errorf("%s: the warning does not name the runbook: %q", tc.name, msg)
		}
	}
}

func TestOpenCodeUserFindingNeverBreaksOnTheTables(t *testing.T) {
	garbage := "this is not a table row\n   x: nonsense\n   0: 0100007F:1000\n   1: ZZZZ:1000 00000000:0000 0A 0:0 0:0 0 1000 0 1\n" + tcpLine(2, lo4, "0A", 1002)
	if level, msg := openCodeUserFinding("http://127.0.0.1:4096", 1000, netFor(garbage, "")); level != "ok" || !strings.Contains(msg, "runs as uid 1002") {
		t.Errorf("rows that do not parse must be skipped, the good row used: %s %q", level, msg)
	}
	read := func(string) ([]byte, error) { return nil, errors.New("no /proc/net here") }
	if level, msg := openCodeUserFinding("http://127.0.0.1:4096", 1000, read); level != "ok" || !strings.Contains(msg, "cannot be read") {
		t.Errorf("an unreadable table: %s %q", level, msg)
	}
	big := func(string) ([]byte, error) { return []byte(strings.Repeat("x", 3<<20)), nil }
	if level, msg := openCodeUserFinding("http://127.0.0.1:4096", 1000, big); level != "ok" || !strings.Contains(msg, "cannot be read") {
		t.Errorf("an oversize table was used: %s %q", level, msg)
	}
	for _, bad := range []string{"", "not a url", "http://", "http://127.0.0.1:99999", "ftp://127.0.0.1:4096"} {
		if level, msg := openCodeUserFinding(bad, 1000, netFor(tcpLine(0, lo4, "0A", 1000), "")); level == "warn" {
			t.Errorf("%q gave a warning: %q", bad, msg)
		}
	}
}

func TestDoctorWarnsWhenOpenCodeRunsAsTheBridgesUser(t *testing.T) {
	h := newDH(t)
	h.env["OPENCODE_URL"] = "http://127.0.0.1:4096"
	h.procNet = netFor(tcpLine(0, lo4, "0A", uint32(h.deps().uid)), "")
	code := h.run("--config", h.f.cfg)
	if code != 1 || !strings.Contains(h.out.String(), "opencode user: the OpenCode server at http://127.0.0.1:4096 runs as the Bridge's own user") {
		t.Fatalf("exit %d\n%s", code, h.all())
	}
	h2 := newDH(t)
	h2.env["OPENCODE_URL"] = "http://127.0.0.1:4096"
	h2.procNet = netFor(tcpLine(0, lo4, "0A", uint32(h2.deps().uid)+1), "")
	if code := h2.run("--config", h2.f.cfg); code != 0 || !strings.Contains(h2.out.String(), "opencode user: the OpenCode server at http://127.0.0.1:4096 runs as uid") {
		t.Fatalf("a separate user: exit %d\n%s", code, h2.all())
	}
	h3 := newDH(t)
	if h3.run("--config", h3.f.cfg); strings.Contains(h3.out.String(), "opencode user:") {
		t.Fatalf("a doctor without the table reader printed the check:\n%s", h3.out.String())
	}
}

func TestStatusNamesWhoRunsOpenCode(t *testing.T) {
	h := newServiceHarness(t)
	h.cfg.OpenCodeURL = "http://127.0.0.1:4096"
	h.procNet = netFor(tcpLine(0, lo4, "0A", uint32(h.uid)), "")
	if code := runService("status", nil, h.deps()); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(h.out.String(), "opencode user: the OpenCode server at http://127.0.0.1:4096 runs as the Bridge's own user") {
		t.Fatalf("%s", h.out.String())
	}
	h2 := newServiceHarness(t)
	h2.cfg.OpenCodeURL = "http://127.0.0.1:4096"
	if runService("status", nil, h2.deps()); strings.Contains(h2.out.String(), "opencode user:") {
		t.Fatalf("a status without the table reader printed the line:\n%s", h2.out.String())
	}
}

func TestProdProcNetReadsOnlyTheTwoTCPTables(t *testing.T) {
	for _, name := range []string{"", "tcp4", "udp", "../tcp", "tcp/../../etc/passwd", "/etc/passwd", "TCP", "tcp6 "} {
		if b, err := prodProcNet(name); err == nil || b != nil {
			t.Errorf("prodProcNet(%q) = %d bytes, %v; want a refusal", name, len(b), err)
		}
	}
	if _, err := os.Stat("/proc/net/tcp"); err != nil {
		t.Skip("no /proc/net/tcp on this host")
	}
	b, err := prodProcNet("tcp")
	if err != nil || !strings.HasPrefix(strings.TrimSpace(string(b)), "sl") {
		t.Fatalf("the real tcp table: %v, %q", err, string(b[:min(len(b), 40)]))
	}
}

// The check only reads: its source names no process, no write, no removal, and opens nothing but the two tables.
func TestOpenCodeUserSourceOnlyReadsTheTwoTables(t *testing.T) {
	src, err := os.ReadFile("opencodeuser.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	for _, bad := range []string{"os/exec", "exec.", "os.Create", "os.WriteFile", "os.Remove", "os.Rename", "os.Chmod", "os.OpenFile", "net.Dial", "net.Listen", "http.", "syscall.", "ioutil"} {
		if strings.Contains(s, bad) {
			t.Errorf("opencodeuser.go uses %q", bad)
		}
	}
	if n := strings.Count(s, "os.Open("); n != 1 || !strings.Contains(s, `os.Open("/proc/net/" + name)`) {
		t.Errorf("opencodeuser.go has %d os.Open calls, want the one of /proc/net/<name>", n)
	}
}

func TestStatusUsesTheConfiguredOpenCodeURL(t *testing.T) {
	h := newServiceHarness(t)
	h.cfg.OpenCodeURL = "http://127.0.0.1:5000" // not the default port
	h.procNet = netFor(tcpLine(0, "0100007F:1388", "0A", uint32(h.uid))+tcpLine(1, lo4, "0A", uint32(h.uid)+1), "")
	if code := runService("status", nil, h.deps()); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(h.out.String(), "opencode user: the OpenCode server at http://127.0.0.1:5000 runs as the Bridge's own user") {
		t.Fatalf("status did not use the configured URL:\n%s", h.out.String())
	}
}

// Review #1117 P3-1: under --from-unit the doctor compares the OpenCode listener with the UNIT's account, not with the process that runs the doctor (often root or the
// operator). Comparing with the caller reads "not the Bridge's own user" for a server that runs as the unit's own user: a false assurance.
func TestDoctorFromUnitComparesTheUnitsUidNotTheCallers(t *testing.T) {
	unitUID := uint32(os.Geteuid()) // the account the unit runs as (the fixture's), which owns the fixture files
	caller := os.Geteuid() + 1      // the process that runs the doctor is another user (root, or the operator)
	show := func(h *dh) string {
		return "Environment=CIRAK_CONFIG=" + h.f.cfg + " OPENCODE_URL=http://127.0.0.1:4096\n"
	}
	// the server listens as the unit's account: the Bridge's own user, whoever runs the doctor
	h := newDH(t)
	h.callerUID = caller
	h.show = show(h)
	h.procNet = netFor(tcpLine(0, lo4, "0A", unitUID), "")
	h.run("--from-unit", "cirak")
	if out := h.out.String(); !strings.Contains(out, "warning  opencode user: the OpenCode server at http://127.0.0.1:4096 runs as the Bridge's own user (uid "+fmt.Sprint(unitUID)+")") {
		t.Fatalf("a server of the unit's account was not recognised:\n%s", out)
	}
	// the server listens as the caller, and the unit runs as another account: a different user than the Bridge's
	h2 := newDH(t)
	h2.callerUID = caller
	h2.show = show(h2)
	h2.procNet = netFor(tcpLine(0, lo4, "0A", uint32(caller)), "")
	h2.run("--from-unit", "cirak")
	if out := h2.out.String(); !strings.Contains(out, "ok       opencode user: the OpenCode server at http://127.0.0.1:4096 runs as uid "+fmt.Sprint(caller)+", not the Bridge's own user") || strings.Contains(out, "warning  opencode user") {
		t.Fatalf("the caller's own server was taken for the unit's:\n%s", out)
	}
}

// Review #1117 P3-2: `cirak status` prints the line only for a warning and for the positive "another user" answer; every "could not check" answer stays silent there (the
// doctor says them).
func TestStatusIsSilentWhenTheOpenCodeUserCouldNotBeChecked(t *testing.T) {
	cases := map[string]struct {
		url string
		tcp string
		rd  func(string) ([]byte, error)
	}{
		"nothing listens":              {"http://127.0.0.1:4096", "", nil},
		"another port listens":         {"http://127.0.0.1:4096", tcpLine(0, "0100007F:1001", "0A", 1000), nil},
		"a non-loopback URL":           {"http://203.0.113.5:4096", tcpLine(0, any4, "0A", 1000), nil},
		"an unusable URL":              {"not a url", tcpLine(0, lo4, "0A", 1000), nil},
		"an unusable port":             {"http://127.0.0.1:99999", tcpLine(0, lo4, "0A", 1000), nil},
		"an unreadable table":          {"http://127.0.0.1:4096", "", func(string) ([]byte, error) { return nil, errors.New("no /proc/net here") }},
		"an oversize table":            {"http://127.0.0.1:4096", "", func(string) ([]byte, error) { return []byte(strings.Repeat("x", 3<<20)), nil }},
		"a connection, not a listener": {"http://127.0.0.1:4096", tcpLine(0, lo4, "01", 1000), nil},
	}
	for name, tc := range cases {
		h := newServiceHarness(t)
		h.cfg.OpenCodeURL = tc.url
		h.procNet = netFor(tc.tcp, "")
		if tc.rd != nil {
			h.procNet = tc.rd
		}
		if code := runService("status", nil, h.deps()); code != 0 {
			t.Fatalf("%s: exit %d", name, code)
		}
		if strings.Contains(h.out.String(), "opencode user:") {
			t.Errorf("%s: status printed a line it could not stand behind:\n%s", name, h.out.String())
		}
	}
	// the two answers it does print
	h := newServiceHarness(t)
	h.cfg.OpenCodeURL = "http://127.0.0.1:4096"
	h.procNet = netFor(tcpLine(0, lo4, "0A", uint32(h.uid)+1), "")
	if runService("status", nil, h.deps()); !strings.Contains(h.out.String(), "opencode user: the OpenCode server at http://127.0.0.1:4096 runs as uid") || !strings.Contains(h.out.String(), "not the Bridge's own user") {
		t.Errorf("another user's server is not named:\n%s", h.out.String())
	}
}

// D71 DQ5 (option a): the warning keeps exit 1 until the server runs as another user. Pinned from every side: the status line, the exit code, a token that does not silence it,
// and the cases that must NOT warn (another uid, nothing seen), so exit 1 means "known to run as the Bridge's uid" and nothing weaker.
func TestDoctorKeepsExitOneWhileOpenCodeRunsAsTheBridgesUser(t *testing.T) {
	h := newDH(t)
	h.env["OPENCODE_URL"] = "http://127.0.0.1:4096"
	h.procNet = netFor(tcpLine(0, lo4, "0A", uint32(h.deps().uid)), "")
	code := h.run("--config", h.f.cfg)
	if code != 1 || !strings.Contains(h.out.String(), "result: warnings (exit 1)") {
		t.Fatalf("exit %d, want 1 and the warnings result line:\n%s", code, h.all())
	}
	// the one acknowledge token that exists (shared_account) does not silence this warning: there is no way to acknowledge it (option b was not chosen)
	h2 := newDH(t)
	h2.env["OPENCODE_URL"] = "http://127.0.0.1:4096"
	h2.env["CIRAK_DOCTOR_ACKNOWLEDGE"] = "shared_account"
	h2.procNet = netFor(tcpLine(0, lo4, "0A", uint32(h2.deps().uid)), "")
	if code := h2.run("--config", h2.f.cfg); code != 1 {
		t.Fatalf("an acknowledge token changed the exit status to %d\n%s", code, h2.all())
	}
	// a server of another uid, and a server nobody can see, are not warnings: exit 0 and no warnings result line
	for name, tables := range map[string]string{"another uid": tcpLine(0, lo4, "0A", uint32(h.deps().uid)+1), "nothing seen": ""} {
		h3 := newDH(t)
		h3.env["OPENCODE_URL"] = "http://127.0.0.1:4096"
		h3.procNet = netFor(tables, "")
		if code := h3.run("--config", h3.f.cfg); code != 0 || strings.Contains(h3.out.String(), "result: warnings") {
			t.Fatalf("%s: exit %d\n%s", name, code, h3.all())
		}
	}
}
