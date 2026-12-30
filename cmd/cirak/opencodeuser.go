package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/nevzatcirak/cirak/internal/config"
)

// ADR-038 Q6 (c) (D67), slice H1: the host-mode OpenCode server runs under a separate OS user, not the Bridge's. `cirak doctor` and `cirak status` say, read-only,
// when the server at harness.opencode.url listens under the Bridge's own uid. The only source is the kernel's TCP tables (/proc/net/tcp and tcp6, whose uid
// column is the owner of the listening socket): nothing is executed, no file of the server's is opened, no network is touched. It is a WARNING, not a
// refusal: H1 is a migration step the operator takes, a server in another network namespace or on another host cannot be seen from here, and a fresh
// install has not moved yet. The runbook is docs/deploy/OPENCODE-SEPARATE-USER.md.

const (
	openCodeUserRunbook = "docs/deploy/OPENCODE-SEPARATE-USER.md"
	ocUserTableCap      = 2 << 20 // a table larger than this is not read (a host with this many sockets is not a workstation)
	tcpListen           = "0A"    // the kernel's state code of a listening socket
)

// prodProcNet reads one of exactly two kernel tables, bounded; any other name is refused.
func prodProcNet(name string) ([]byte, error) {
	if name != "tcp" && name != "tcp6" {
		return nil, fmt.Errorf("proc net table %q is not read", name)
	}
	f, err := os.Open("/proc/net/" + name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, ocUserTableCap+1))
	if err != nil {
		return nil, err
	}
	if len(b) > ocUserTableCap {
		return nil, fmt.Errorf("proc net table %q is over %d bytes", name, ocUserTableCap)
	}
	return b, nil
}

// openCodeListeners finds the uids of the listening sockets of the OpenCode server at rawURL. unknown is empty when at least one listener was seen; otherwise it is the
// clause that says why the owner could not be determined (a URL this check does not understand, a non-loopback address, an unreadable table, nothing listening here).
// shown is the redacted URL. It is the one reader of the kernel tables that the doctor's warning (openCodeUserFinding) and the ADR-040 same-uid gate of the
// extensions socket (extensionsOwnerGate) share.
func openCodeListeners(rawURL string, read func(string) ([]byte, error)) (uids []int, shown, unknown string) {
	shown = config.RedactURL(rawURL)
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, shown, "the OpenCode URL is not a URL this check understands, so who runs the server was not checked"
	}
	port := 80
	if u.Scheme == "https" {
		port = 443
	}
	if p := u.Port(); p != "" {
		n, perr := strconv.Atoi(p)
		if perr != nil || n < 1 || n > 65535 {
			return nil, shown, "the OpenCode URL has no valid port, so who runs the server was not checked"
		}
		port = n
	}
	var v4, v6 bool // which loopback families the host name stands for
	switch host := strings.ToLower(u.Hostname()); {
	case host == "localhost":
		v4, v6 = true, true
	case net.ParseIP(host) != nil && net.ParseIP(host).IsLoopback():
		if net.ParseIP(host).To4() != nil {
			v4 = true
		} else {
			v6 = true
		}
	default:
		return nil, shown, fmt.Sprintf("the OpenCode server at %s is not a loopback address, so who runs it cannot be seen from this host", shown)
	}
	if read == nil {
		return nil, shown, fmt.Sprintf("the kernel's TCP table cannot be read here, so who runs the OpenCode server at %s was not checked", shown)
	}
	tcp, err := read("tcp")
	if err != nil || len(tcp) > ocUserTableCap {
		return nil, shown, fmt.Sprintf("the kernel's TCP table cannot be read here, so who runs the OpenCode server at %s was not checked", shown)
	}
	tcp6, err := read("tcp6")
	if err != nil || len(tcp6) > ocUserTableCap {
		tcp6 = nil // no IPv6 on this host (or an unusable table): the IPv4 table decides
	}
	scan := func(table []byte, six bool) {
		for _, line := range strings.Split(string(table), "\n") {
			f := strings.Fields(line)
			if len(f) < 8 || !strings.HasSuffix(f[0], ":") || f[3] != tcpListen {
				continue
			}
			addr, p, ok := splitHexAddr(f[1])
			if !ok || p != port {
				continue
			}
			uid, uerr := strconv.Atoi(f[7])
			if uerr != nil || uid < 0 {
				continue
			}
			var hit bool
			switch {
			case !six:
				hit = v4 && (addr == "00000000" || addr == "0100007F")
			default:
				wild := addr == "00000000000000000000000000000000"
				hit = wild && (v4 || v6) || v6 && addr == "00000000000000000000000001000000"
			}
			if hit {
				uids = append(uids, uid)
			}
		}
	}
	scan(tcp, false)
	scan(tcp6, true)
	if len(uids) == 0 {
		return nil, shown, fmt.Sprintf("no listening socket on the port of %s was seen from this host, so who runs the OpenCode server was not checked", shown)
	}
	return uids, shown, ""
}

// openCodeSilent says the kernel's tables SHOW that nothing listens on the port of the OpenCode URL in this network namespace: the URL is a loopback one this check understands, the IPv4
// table was read, and no row in the listening state has that port, on any local address (a row that cannot be read is "not silent"). It is the one fact DOCKER-7 adds to the answer
// of the same-uid rule for a Bridge in a container; every other case is still extensionsOwnerGate's.
func openCodeSilent(rawURL string, read func(string) ([]byte, error)) bool {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || read == nil {
		return false
	}
	port := 80
	if u.Scheme == "https" {
		port = 443
	}
	if p := u.Port(); p != "" {
		n, perr := strconv.Atoi(p)
		if perr != nil || n < 1 || n > 65535 {
			return false
		}
		port = n
	}
	if host := strings.ToLower(u.Hostname()); host != "localhost" && (net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback()) {
		return false // a server elsewhere is not "nothing listens here"
	}
	tcp, err := read("tcp")
	if err != nil || len(tcp) > ocUserTableCap {
		return false
	}
	tcp6, err := read("tcp6")
	switch {
	case err == nil && len(tcp6) > ocUserTableCap:
		return false // a table over the bound is a table that could not be read: not silence
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return false // only "there is no such table" is "no IPv6 here" (FIX-2672, R2672-D P2-1); any other error is a table that could not be read
	case err != nil:
		tcp6 = nil
	}
	for _, table := range [][]byte{tcp, tcp6} {
		for _, line := range strings.Split(string(table), "\n") {
			f := strings.Fields(line)
			if len(f) < 8 || !strings.HasSuffix(f[0], ":") || f[3] != tcpListen {
				continue
			}
			if _, p, ok := splitHexAddr(f[1]); !ok || p == port {
				return false
			}
		}
	}
	return true
}

// openCodeUserFinding answers for the OpenCode server at rawURL: level "warn" when a listening socket on its port is owned by bridgeUID, otherwise "ok" with the
// reason (another user, nothing listening here, not a loopback address, the tables unreadable). msg is a clause for a line that starts with "opencode user: ".
func openCodeUserFinding(rawURL string, bridgeUID int, read func(string) ([]byte, error)) (level, msg string) {
	uids, shown, unknown := openCodeListeners(rawURL, read)
	if unknown != "" {
		return "ok", unknown
	}
	for _, uid := range uids {
		if uid == bridgeUID {
			return "warn", fmt.Sprintf("the OpenCode server at %s runs as the Bridge's own user (uid %d): an injected OpenCode session could read the Bridge's state; ADR-038 Q6 (c) moves it to a separate OS user, see %s", shown, uid, openCodeUserRunbook)
		}
	}
	return "ok", fmt.Sprintf("the OpenCode server at %s runs as uid %d, not the Bridge's own user", shown, uids[0])
}

// The closed words of the same-uid gate of the extensions socket (ADR-040 3.1 "Same-user reach", D87 item 1 (3)).
const (
	gateSameUser     = "same_user"     // the harness listener runs as the socket's owner
	gateOwnerUnknown = "owner_unknown" // who runs the listener could not be determined: fail closed
	extensionsGateOK = ""
)

// extensionsOwnerGate is the ADR-040 same-uid rule for console.extensions_socket: the write socket is refused while the harness listener (the OpenCode server at
// openCodeURL) runs under the socket owner's uid (bridgeUID), and refused when the owner cannot be determined (fail closed). The word is "" when the listener was seen
// under another uid. detail is a sentence for a log line or a refusal, with the URL redacted, never a secret.
func extensionsOwnerGate(openCodeURL string, bridgeUID int, read func(string) ([]byte, error)) (word, detail string) {
	uids, shown, unknown := openCodeListeners(openCodeURL, read)
	if unknown != "" {
		return gateOwnerUnknown, "who runs the harness listener could not be determined, so the console approval is refused (fail closed): " + unknown
	}
	for _, uid := range uids {
		if uid == bridgeUID {
			return gateSameUser, fmt.Sprintf("the harness listener at %s runs as the socket owner's own user (uid %d): a process of that user could dial the extensions socket, so the console approval is refused; move the OpenCode server to a separate OS user (ADR-038 Q6 (c), %s) or approve with `cirak claude extensions approve` on the host", shown, uid, openCodeUserRunbook)
		}
	}
	return extensionsGateOK, ""
}

// splitHexAddr splits a "ADDR:PORT" column of /proc/net/tcp (hex; the address is 8 or 32 hex digits).
func splitHexAddr(s string) (addr string, port int, ok bool) {
	i := strings.LastIndexByte(s, ':')
	if i <= 0 || (i != 8 && i != 32) {
		return "", 0, false
	}
	p, err := strconv.ParseUint(s[i+1:], 16, 32)
	if err != nil || p == 0 || p > 65535 {
		return "", 0, false
	}
	for _, c := range s[:i] {
		if !strings.ContainsRune("0123456789ABCDEFabcdef", c) {
			return "", 0, false
		}
	}
	return strings.ToUpper(s[:i]), int(p), true
}

// checkOpenCodeUser is the doctor's line. d.procNet nil: the check is off (a test, or a platform without /proc).
func checkOpenCodeUser(rep *report, env func(string) string, d doctorDeps) {
	if d.procNet == nil {
		return
	}
	base := env("OPENCODE_URL")
	if base == "" {
		base = defaultOpenCode
	}
	level, msg := openCodeUserFinding(base, d.serviceUID(), d.procNet)
	if level == "warn" {
		rep.warn("opencode user: %s", msg)
		return
	}
	rep.ok("opencode user: %s", msg)
}

// openCodeUserLine is the line of `cirak status`: the same finding, printed only when it is a warning or a positive "another user" answer; the "could not
// check" answers stay silent there (the doctor says them).
func (s *service) openCodeUserLine() {
	if s.d.procNet == nil || s.d.goos != "linux" {
		return
	}
	base := s.cfg.OpenCodeURL
	if base == "" {
		base = defaultOpenCode
	}
	level, msg := openCodeUserFinding(base, s.d.uid, s.d.procNet)
	if level == "warn" || strings.Contains(msg, "not the Bridge's own user") {
		fmt.Fprintf(s.d.stdout, "opencode user: %s\n", msg)
	}
}
