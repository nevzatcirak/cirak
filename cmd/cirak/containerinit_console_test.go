package main

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/console"
	"github.com/nevzatcirak/cirak/internal/projects"
)

// DOCKER-6 part 1 (task #2639, ADR-038 A17 4.4, D198): the first start also writes the part a person needs to sign in and to onboard a project: the dashboard socket, the console (its listen
// address, the certificate, the sockets, the host, the one identity, the gate's secret file, the password sign-in directory of D188) and the projects part (clone root, registry, the
// organisations the operator allows). Nothing of it is written unless asked; what is written is accepted by the loader, the console's own validation and the projects' own loader.

func consoleArgs(c *ci, extra ...string) []string {
	a := []string{"--with-console", "--console-listen", "10.30.0.3:8444", "--console-dir", filepath.Join(c.dir, "run"), "--console-password-dir", filepath.Join(c.dir, "pw"),
		"--gate-secret-file", filepath.Join(c.dir, "gate.secret"), "--console-tls-cert", filepath.Join(c.dir, "console-tls.crt"), "--console-tls-key", filepath.Join(c.dir, "console-tls.key"), "--projects-dir", filepath.Join(c.dir, "projects"), "--remote-allow", "nevzatcirak,shyntr"}
	return c.args(append(a, extra...)...)
}

func readCfg(t *testing.T, c *ci) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(c.dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestTheFirstStartWritesTheConsolePartTheSecretAndTheDirectoriesOnlyWhenAsked(t *testing.T) {
	plain := newCI(t)
	if code, _, e := plain.run(plain.args()); code != 0 {
		t.Fatal(e)
	}
	m := readCfg(t, plain)
	for _, k := range []string{"console", "dashboard", "projects"} {
		if _, ok := m[k]; ok {
			t.Errorf("a first start without the flags wrote %q", k)
		}
	}
	c := newCI(t)
	code, out, e := c.run(consoleArgs(c))
	if code != 0 {
		t.Fatalf("exit %d: %s %s", code, out, e)
	}
	m = readCfg(t, c)
	con, _ := m["console"].(map[string]any)
	if con == nil || con["listen"] != "10.30.0.3:8444" || con["password_dir"] != filepath.Join(c.dir, "pw") || con["gate_secret_file"] != filepath.Join(c.dir, "gate.secret") {
		t.Fatalf("console part: %v", con)
	}
	if con["socket"] != filepath.Join(c.dir, "run", "dashboard.sock") || con["projects_socket"] != filepath.Join(c.dir, "run", "projects.sock") {
		t.Errorf("sockets: %v", con)
	}
	if lc, _ := m["lifecycle"].(map[string]any); lc == nil || lc["config_file"] != filepath.Join(c.dir, "projects", "lifecycle.json") {
		t.Errorf("lifecycle part: %v", m["lifecycle"])
	}
	if d, _ := m["dashboard"].(map[string]any); d == nil || d["socket"] != filepath.Join(c.dir, "run", "dashboard.sock") {
		t.Errorf("dashboard part: %v", m["dashboard"])
	}
	pr, _ := m["projects"].(map[string]any)
	if pr == nil || pr["clone_root"] != filepath.Join(c.dir, "projects", "clones") || pr["registry_dir"] != filepath.Join(c.dir, "projects", "registry") {
		t.Fatalf("projects part: %v", pr)
	}
	if al, _ := pr["remote_allow"].([]any); len(al) != 2 || al[0] != "nevzatcirak" || al[1] != "shyntr" {
		t.Errorf("remote_allow: %v", pr["remote_allow"])
	}
	// the files and directories: the secret 0600 and never printed, the password directory 0700, the project directories 0700
	sec, err := os.ReadFile(filepath.Join(c.dir, "gate.secret"))
	if err != nil || len(strings.TrimSpace(string(sec))) < 32 {
		t.Fatalf("gate secret: %q %v", sec, err)
	}
	if strings.Contains(out+e, strings.TrimSpace(string(sec))) {
		t.Error("the gate's secret is in the output")
	}
	for p, want := range map[string]os.FileMode{"gate.secret": 0o600, "projects/lifecycle.json": 0o600, "pw": 0o700, "projects/clones": 0o700, "projects/registry": 0o700} {
		fi, err := os.Stat(filepath.Join(c.dir, p))
		if err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want %v", p, fi, err, want)
		}
	}
	// FIX-2672 (D204): two pairs. The Bridge's certificate names the Bridge's address only; the console's names the console's address, the host's loopback and localhost; the console's configuration
	// points at its own pair, and the Bridge's key is not the console's.
	bridge := certOf(t, readAll(t, filepath.Join(c.dir, "tls.crt")))
	if len(bridge.IPAddresses) != 1 || bridge.IPAddresses[0].String() != "10.30.0.2" || len(bridge.DNSNames) != 0 {
		t.Errorf("the Bridge's certificate names: ips %v dns %v", bridge.IPAddresses, bridge.DNSNames)
	}
	con2 := certOf(t, readAll(t, filepath.Join(c.dir, "console-tls.crt")))
	have := map[string]bool{}
	for _, ip := range con2.IPAddresses {
		have[ip.String()] = true
	}
	if !have["10.30.0.3"] || !have["127.0.0.1"] || have["10.30.0.2"] || len(con2.DNSNames) != 1 || con2.DNSNames[0] != "localhost" {
		t.Errorf("the console's certificate names: ips %v dns %v", con2.IPAddresses, con2.DNSNames)
	}
	if con["tls_cert"] != filepath.Join(c.dir, "console-tls.crt") || con["tls_key"] != filepath.Join(c.dir, "console-tls.key") {
		t.Errorf("the console's configuration does not point at its own pair: %v %v", con["tls_cert"], con["tls_key"])
	}
	if string(readAll(t, filepath.Join(c.dir, "tls.key"))) == string(readAll(t, filepath.Join(c.dir, "console-tls.key"))) {
		t.Error("the console and the Bridge have the same key")
	}
	for p, want := range map[string]os.FileMode{"console-tls.key": 0o600, "console-tls.crt": 0o640} {
		if fi, err := os.Stat(filepath.Join(c.dir, p)); err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want %v", p, fi, err, want)
		}
	}
}

func certOf(t *testing.T, pemBytes []byte) *x509.Certificate {
	t.Helper()
	blk, _ := pem.Decode(pemBytes)
	cert, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

func readAll(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// What it wrote is accepted by the program's own validators: `config check`, the console's start refusals (with the files it made, in their modes) and the projects' loader.
func TestWhatTheFirstStartWritesForTheConsoleAndProjectsIsAcceptedByTheLoaders(t *testing.T) {
	c := newCI(t)
	if code, _, e := c.run(consoleArgs(c)); code != 0 {
		t.Fatal(e)
	}
	// with the workspace part too: the console still gets no workspaces socket (DQ-DOCKER-6-2: its start refuses while no harness listener is seen, and in a container nothing listens there)
	w := newCI(t)
	tpl := filepath.Join(w.dir, "workspaces.json")
	if err := os.WriteFile(tpl, []byte(`{"formatVersion":2,"templates":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ws := []string{"--with-workspaces", "--templates", tpl, "--state-dir", filepath.Join(w.dir, "ws"), "--artifact-dir", filepath.Join(w.dir, "art"), "--docker-host", "unix://" + filepath.Join(w.dir, "f.sock"), "--daemon-uid", "1005"}
	if code, _, e := w.run(consoleArgs(w, ws...)); code != 0 {
		t.Fatal(e)
	}
	// DOCKER-7 (D201 on DQ-DOCKER-6-2): with the workspace part the console gets its workspaces socket, so that its Start and Stop work (the gate is sure in a container)
	if con, _ := readCfg(t, w)["console"].(map[string]any); con["workspaces_socket"] != filepath.Join(w.dir, "run", "workspaces.sock") {
		t.Errorf("no console.workspaces_socket with the workspace part: %v", con)
	}
	cfg := filepath.Join(c.dir, "config.json")
	home := t.TempDir()
	env := map[string]string{"CIRAK_CONFIG": cfg, "HOME": home, "XDG_STATE_HOME": filepath.Join(home, "state"), "PATH": os.Getenv("PATH")}
	if code, out := configCheckWith(t, env); code == 2 || strings.Contains(out, "REFUSED") {
		t.Errorf("config check: exit %d\n%s", code, out)
	}
	get := func(k string) string { return env[k] }
	loaded, err := loadEffective(serveFlags{config: cfg}, get, uint32(os.Getuid()), func() (string, error) { return home, nil })
	if err != nil {
		t.Fatal(err)
	}
	cc, err := console.ConfigFromEnv(loaded.res.Get)
	if err == nil {
		err = cc.Validate()
	}
	if err != nil {
		t.Fatalf("the console refuses what the first start wrote: %v", err)
	}
	if cc.PasswordDir == "" || len(cc.Identities) != 1 || cc.Identities[0].User != "owner" || len(cc.Hosts) != 1 || cc.Hosts[0] != "localhost" || cc.Login != "" && cc.Login != "proxy" {
		t.Errorf("console config: %+v", cc)
	}
	// the console's own opening checks the files in their modes (the gate's secret, the password directory)
	if _, err := console.Open(cc, uint32(os.Getuid())); err != nil {
		t.Errorf("console.Open refuses what the first start made: %v", err)
	}
	pcp, err := projects.FromEnv(loaded.res.Get)
	pc := *pcp
	if err != nil {
		t.Fatalf("the projects loader refuses: %v", err)
	}
	if len(pc.RemoteAllow) != 2 || pc.CloneRoot != filepath.Join(c.dir, "projects", "clones") {
		t.Errorf("projects config: %+v", pc)
	}
	// onboarding is ON, not only allowed: the config check says the tool is registered (the clone root is a lifecycle root with the mode onboard)
	if _, out := configCheckWith(t, env); !strings.Contains(out, "onboard_repository registered") {
		t.Errorf("onboarding is not on:\n%s", out)
	}
}

// The console and projects flags are all-or-nothing and refuse what the daemon would refuse, before a byte is written.
func TestTheConsoleAndProjectsFlagsAreRefusedWhenIncompleteOrWrong(t *testing.T) {
	base := func(c *ci) []string { return consoleArgs(c) }
	cases := map[string]func(c *ci) []string{
		"console listen outside the compose address range": func(c *ci) []string { return replaceArg(base(c), "--console-listen", "0.0.0.0:8444") },
		"console listen the same as the Bridge's":          func(c *ci) []string { return replaceArg(base(c), "--console-listen", "10.30.0.2:8443") },
		"a relative console dir":                           func(c *ci) []string { return replaceArg(base(c), "--console-dir", "run") },
		"projects without an organisation":                 func(c *ci) []string { return replaceArg(base(c), "--remote-allow", "") },
		"an organisation that is not a plain name":         func(c *ci) []string { return replaceArg(base(c), "--remote-allow", "Shyntr") },
		"an organisation with a slash":                     func(c *ci) []string { return replaceArg(base(c), "--remote-allow", "a/b") },
		"a relative gate secret":                           func(c *ci) []string { return replaceArg(base(c), "--gate-secret-file", "gate.secret") },
		"an e-mail that is not local@domain":               func(c *ci) []string { return append(base(c), "--console-email", "nobody") },
		"a principal that is not a login":                  func(c *ci) []string { return replaceArg(base(c), "--principal", "ow ner") },
		// FIX-DOCKER6 P3-3: every path must be clean as it stands (the rule `Clean(v) != v` is pinned by each of these)
		"an unclean projects dir (dot dot)":         func(c *ci) []string { return replaceArg(base(c), "--projects-dir", c.dir+"/a/../projects") },
		"an unclean console dir (double /)":         func(c *ci) []string { return replaceArg(base(c), "--console-dir", c.dir+"//run") },
		"a password dir with a trailing /":          func(c *ci) []string { return replaceArg(base(c), "--console-password-dir", c.dir+"/pw/") },
		"no console certificate":                    func(c *ci) []string { return dropArg(base(c), "--console-tls-cert") },
		"no console key":                            func(c *ci) []string { return dropArg(base(c), "--console-tls-key") },
		"the console's key is the Bridge's":         func(c *ci) []string { return replaceArg(base(c), "--console-tls-key", c.dir+"/tls.key") },
		"the console's certificate is the Bridge's": func(c *ci) []string { return replaceArg(base(c), "--console-tls-cert", c.dir+"/tls.crt") },
		"a gate secret path with a dot part":        func(c *ci) []string { return replaceArg(base(c), "--gate-secret-file", c.dir+"/./gate.secret") },
		// FIX-DOCKER6 P3-1: a file whose directory does not exist is refused BEFORE the token, the certificate or the key is written
		"a gate secret in a directory that is not there": func(c *ci) []string { return replaceArg(base(c), "--gate-secret-file", c.dir+"/nodir/gate.secret") },
	}
	for name, mk := range cases {
		c := newCI(t)
		if code, _, _ := c.run(mk(c)); code == 0 {
			t.Errorf("%s: accepted", name)
		}
		if _, err := os.Lstat(filepath.Join(c.dir, "config.json")); err == nil {
			t.Errorf("%s: a configuration was written", name)
		}
		if _, err := os.Lstat(filepath.Join(c.dir, "gate.secret")); err == nil {
			t.Errorf("%s: a secret was written", name)
		}
		for _, f := range []string{"token", "tls.crt", "tls.key"} {
			if _, err := os.Lstat(filepath.Join(c.dir, f)); err == nil {
				t.Errorf("%s: %s was written before the refusal (a second run would then say a file is in the way)", name, f)
			}
		}
	}
	// the console's part without the projects' and the other way round are both fine: each is its own switch
	c := newCI(t)
	only := []string{"--with-console", "--console-listen", "10.30.0.3:8444", "--console-dir", filepath.Join(c.dir, "run"), "--console-password-dir", filepath.Join(c.dir, "pw"), "--gate-secret-file", filepath.Join(c.dir, "gate.secret"), "--console-tls-cert", filepath.Join(c.dir, "console-tls.crt"), "--console-tls-key", filepath.Join(c.dir, "console-tls.key")}
	if code, _, e := c.run(c.args(only...)); code != 0 {
		t.Errorf("the console alone: %s", e)
	}
	if _, ok := readCfg(t, c)["projects"]; ok {
		t.Error("projects written without their flags")
	}
	if con, _ := readCfg(t, c)["console"].(map[string]any); con != nil {
		if _, ok := con["projects_socket"]; ok {
			t.Error("a projects socket without the projects part: the Bridge would refuse the start")
		}
	}
}

func replaceArg(a []string, name, val string) []string {
	out := append([]string{}, a...)
	for i := 0; i+1 < len(out); i++ {
		if out[i] == name {
			out[i+1] = val
			return out
		}
	}
	return append(out, name, val)
}

// The second time changes nothing and does not make a new secret; the renewal of the certificate keeps both addresses.
func TestTheSecondFirstStartChangesNothingAndTheRenewalKeepsBothAddresses(t *testing.T) {
	c := newCI(t)
	if code, _, e := c.run(consoleArgs(c)); code != 0 {
		t.Fatal(e)
	}
	before := readAll(t, filepath.Join(c.dir, "gate.secret"))
	if code, out, _ := c.run(consoleArgs(c)); code != 0 || !strings.Contains(out, "already there") {
		t.Errorf("second run: %d %q", code, out)
	}
	if string(readAll(t, filepath.Join(c.dir, "gate.secret"))) != string(before) {
		t.Error("the second first start made a new secret")
	}
	oldBridge, oldConsole := readAll(t, filepath.Join(c.dir, "tls.crt")), readAll(t, filepath.Join(c.dir, "console-tls.crt"))
	if code, _, e := c.run([]string{"--config", filepath.Join(c.dir, "config.json"), "--renew-cert"}); code != 0 {
		t.Fatal(e)
	}
	if string(readAll(t, filepath.Join(c.dir, "tls.crt"))) == string(oldBridge) || string(readAll(t, filepath.Join(c.dir, "console-tls.crt"))) == string(oldConsole) {
		t.Error("the renewal did not renew both pairs")
	}
	for _, pair := range [][2]string{{"tls.crt", "tls.key"}, {"console-tls.crt", "console-tls.key"}} {
		if _, err := tls.X509KeyPair(readAll(t, filepath.Join(c.dir, pair[0])), readAll(t, filepath.Join(c.dir, pair[1]))); err != nil {
			t.Errorf("%s and %s are not a pair after the renewal: %v", pair[0], pair[1], err)
		}
	}
	bridge := certOf(t, readAll(t, filepath.Join(c.dir, "tls.crt")))
	con := certOf(t, readAll(t, filepath.Join(c.dir, "console-tls.crt")))
	if len(bridge.IPAddresses) != 1 || bridge.IPAddresses[0].String() != "10.30.0.2" || len(bridge.DNSNames) != 0 {
		t.Errorf("after the renewal the Bridge's certificate names: ips %v dns %v", bridge.IPAddresses, bridge.DNSNames)
	}
	have := map[string]bool{}
	for _, ip := range con.IPAddresses {
		have[ip.String()] = true
	}
	if !have["10.30.0.3"] || !have["127.0.0.1"] || have["10.30.0.2"] || len(con.DNSNames) != 1 {
		t.Errorf("after the renewal the console's certificate names: ips %v dns %v", con.IPAddresses, con.DNSNames)
	}
}

func dropArg(a []string, name string) []string {
	var out []string
	for i := 0; i < len(a); i++ {
		if a[i] == name {
			i++
			continue
		}
		out = append(out, a[i])
	}
	return out
}
