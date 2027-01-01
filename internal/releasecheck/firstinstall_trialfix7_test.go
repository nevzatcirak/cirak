package releasecheck

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TRIAL-FIX-5 (#3113): the console's gate takes a Host with NO port (console.hosts are names; a Host that holds a colon is refused, reason "host"), so a console published on 8444 was refused for every
// browser ("https://localhost:8444" sends Host: localhost:8444: 403 on /login/password, /login and /). The way is mended, not the check: the console is published on the host's port 443 (loopback
// only) and the address is https://localhost. The same for the connector: the Bridge takes the Host of its public origin (no port), as the proxy in front of it sends it.

func TestTheConsoleIsPublishedOnPort443SoThatItsAddressHasNoPort(t *testing.T) {
	compose := read(t, "deploy/cirak-container/compose.filtered.yaml")
	if !strings.Contains(compose, `"127.0.0.1:${CIRAK_CONSOLE_PORT:-443}:8444"`) || strings.Contains(compose, "CIRAK_CONSOLE_PORT:-8444") {
		t.Error("the compose file does not publish the console on loopback port 443 by default")
	}
	if env := read(t, "deploy/cirak-container/.env.example"); !strings.Contains(env, "\nCIRAK_CONSOLE_PORT=443\n") {
		t.Error(".env.example does not say CIRAK_CONSOLE_PORT=443")
	}
	for _, p := range []string{"README.md", "docs/deploy/CIRAK_CONTAINER.md", "deploy/cirak-container/first-install.sh", "cmd/cirak/containerinit.go"} {
		for i, l := range strings.Split(read(t, p), "\n") {
			if strings.Contains(l, "https://localhost:8444") && !strings.Contains(l, "is refused") {
				t.Errorf("%s:%d tells a person to open an address the console's gate refuses: %s", p, i+1, strings.TrimSpace(l))
			}
		}
	}
	// the trial goes to the console and to the connector the way a browser and a proxy would: a Host without a port
	src := read(t, trialText)
	for _, bad := range []string{"localhost:8444", "cirak.example.com:8443"} {
		for i, l := range strings.Split(src, "\n") {
			if strings.Contains(l, bad) && !strings.HasPrefix(strings.TrimSpace(l), "#") {
				t.Errorf("the trial line %d sends a Host with a port (%s): %s", i+1, bad, strings.TrimSpace(l))
			}
		}
	}
	for _, want := range []string{"base=https://localhost\n", "--resolve localhost:443:127.0.0.1", "--connect-to cirak.example.com:443:10.30.0.2:8443", "https://cirak.example.com/mcp", `"$base/settings"`} {
		if !strings.Contains(src, want) {
			t.Errorf("the trial lacks %q", want)
		}
	}
	if strings.Count(src, `"$base/"`) != 0 {
		t.Error("the trial still takes the Overview (503 with no data source behind the Bridge) for the proof of a sign-in")
	}
}

// a port that something listens on is said before anything is changed; the address it tells is https://localhost only on 443
func TestAListenerOnTheConsolesPortStopsTheScriptBeforeAnythingIsChanged(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	port := l.Addr().(*net.TCPAddr).Port
	f := newFI(t)
	ex := filepath.Join(f.dir, ".env.example")
	b, _ := os.ReadFile(ex)
	lines := strings.Split(string(b), "\n")
	for i, ln := range lines {
		if strings.HasPrefix(ln, "CIRAK_CONSOLE_PORT=") {
			lines[i] = "CIRAK_CONSOLE_PORT=" + strconv.Itoa(port)
		}
	}
	if err := os.WriteFile(ex, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out := f.run("y\n", args()...)
	if code == 0 || !strings.Contains(out, "something listens on 127.0.0.1:"+strconv.Itoa(port)) || !strings.Contains(out, "Host with no port") || !strings.Contains(out, "Nothing was changed.") || !f.nothingRan() {
		t.Errorf("exit %d, calls %q:\n%s", code, f.calls(), out)
	}
}

func TestTheScriptNamesTheConsolesAddressWithNoPortOnPort443AndSaysWhyOtherwise(t *testing.T) {
	if c, err := net.Dial("tcp", "127.0.0.1:443"); err == nil {
		c.Close()
		t.Skip("something listens on this machine's 127.0.0.1:443: the script's own check would stop")
	}
	f := newFI(t)
	ex := filepath.Join(f.dir, ".env.example")
	b, _ := os.ReadFile(ex)
	s := regexpReplace(string(b), "CIRAK_CONSOLE_PORT=[0-9]+", "CIRAK_CONSOLE_PORT=443")
	if err := os.WriteFile(ex, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out := f.run("y\n", args()...)
	if code != 0 || !strings.Contains(out, "Started. The console is on https://localhost: its one-time setup code") {
		t.Errorf("port 443: exit %d:\n%s", code, out)
	}
	g := newFI(t) // another port (the test's own free one): the address is said to be refused unless a proxy sends Host: localhost
	code, out = g.run("y\n", args()...)
	if code != 0 || !strings.Contains(out, "refused by the console's gate, which takes a Host with no port") {
		t.Errorf("another port: exit %d:\n%s", code, out)
	}
}

func regexpReplace(s, pat, with string) string {
	i := strings.Index(s, strings.SplitN(pat, "=", 2)[0]+"=")
	if i < 0 {
		return s
	}
	j := strings.Index(s[i:], "\n")
	return s[:i] + with + s[i+j:]
}
