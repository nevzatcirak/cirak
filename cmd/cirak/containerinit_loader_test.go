package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// FIX-2491 (review #2502 P2-2, P1-1..3): the first start is proved by the loader, not by the parser alone. `container-init` writes, then `cirak config check` (the very validators the start runs)
// reads what it wrote, once plain and once with the environment the compose file gives the `cirak` service. Each of the three P1 would have failed this test in one line.

// composeEnv is the `environment:` list of one service of a compose file, as KEY=VALUE pairs (the file is plain: two-space services, `- K=V` items).
func composeEnv(t *testing.T, file, service string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	in, listed := false, false
	for _, l := range strings.Split(string(raw), "\n") {
		switch {
		case l == "  "+service+":":
			in, listed = true, false
		case in && strings.HasPrefix(l, "  ") && !strings.HasPrefix(l, "   ") && strings.TrimSpace(l) != "":
			in, listed = false, false
		case in && l == "    environment:":
			listed = true
		case in && listed && strings.HasPrefix(l, "      - "):
			kv := strings.SplitN(strings.TrimPrefix(l, "      - "), "=", 2)
			if len(kv) == 2 {
				env[kv[0]] = kv[1]
			}
		case in && listed && !strings.HasPrefix(l, "      "):
			listed = false
		}
	}
	return env
}

func configCheckWith(t *testing.T, env map[string]string) (int, string) {
	t.Helper()
	var out, errb bytes.Buffer
	var environ []string
	for k, v := range env {
		environ = append(environ, k+"="+v)
	}
	code := runConfig([]string{"check"}, func(k string) string { return env[k] }, environ, os.Getuid(), &out, &errb)
	return code, out.String() + errb.String()
}

func TestTheFileTheFirstStartWritesIsOneTheLoaderAcceptsPlainAndWithTheComposeEnvironment(t *testing.T) {
	c := newCI(t)
	if code, _, e := c.run(c.args()); code != 0 {
		t.Fatalf("first start: %s", e)
	}
	cfg := filepath.Join(c.dir, "config.json")
	if fi, _ := os.Stat(cfg); fi.Mode().Perm() != 0o600 { // the loader accepts exactly 0600 (internal/config/file.go)
		t.Errorf("config.json is %v: the loader refuses anything but 0600", fi.Mode().Perm())
	}
	home := t.TempDir()
	base := map[string]string{"CIRAK_CONFIG": cfg, "HOME": home, "XDG_STATE_HOME": filepath.Join(home, "state"), "PATH": os.Getenv("PATH")}
	if code, out := configCheckWith(t, base); code == 2 || strings.Contains(out, "REFUSED") {
		t.Errorf("config check on what the first start wrote (plain): exit %d\n%s", code, out)
	}
	env := composeEnv(t, filepath.Join("..", "..", "deploy", "cirak-container", "compose.filtered.yaml"), "cirak")
	if env["CIRAK_CONFIG"] == "" {
		t.Fatal("no environment found for the cirak service of compose.filtered.yaml (the parser of this test is wrong)")
	}
	withCompose := map[string]string{}
	for k, v := range base {
		withCompose[k] = v
	}
	for k, v := range env {
		if k != "CIRAK_CONFIG" && k != "HOME" && k != "XDG_STATE_HOME" { // those three name the volume's paths of the container, the test's are in its temp directory
			withCompose[k] = v
		}
	}
	if code, out := configCheckWith(t, withCompose); code == 2 || strings.Contains(out, "REFUSED") {
		t.Errorf("config check with the environment of the compose file's cirak service: exit %d\n%s", code, out)
	}
}

// With the workspace flags the first start writes the part the filtered mode needs, daemon uid included (D189), and the loader accepts it as the compose file would run it.
func TestTheWorkspacePartOfTheFirstStartNeedsTheDaemonsUIDAndTheLoaderAcceptsIt(t *testing.T) {
	c := newCI(t)
	tpl := filepath.Join(c.dir, "workspaces.json")
	if err := os.WriteFile(tpl, []byte(`{"formatVersion":2,"templates":{}}`), 0o640); err != nil {
		t.Fatal(err)
	}
	extra := []string{"--with-workspaces", "--templates", tpl, "--state-dir", filepath.Join(c.dir, "ws"), "--artifact-dir", filepath.Join(c.dir, "art"), "--docker-host", "unix://" + filepath.Join(c.dir, "f.sock")}
	if code, _, e := c.run(c.args(extra...)); code == 0 || !strings.Contains(e, "--daemon-uid") {
		t.Fatalf("with no daemon uid: %d %q", code, e)
	}
	for _, bad := range []string{"0", "2147483648"} {
		if code, _, _ := c.run(c.args(append(extra, "--daemon-uid", bad)...)); code == 0 {
			t.Errorf("daemon uid %s accepted", bad)
		}
	}
	if code, _, e := c.run(c.args(append(extra, "--daemon-uid", "1005")...)); code != 0 {
		t.Fatalf("with the daemon uid: %s", e)
	}
	raw, _ := os.ReadFile(filepath.Join(c.dir, "config.json"))
	if !strings.Contains(string(raw), `"daemon_uid": "1005"`) {
		t.Errorf("the configuration lacks the daemon uid:\n%s", raw)
	}
}

// composeList is one list key (`volumes:` or `environment:`) of one service of a compose file, as the raw items (the file is plain: two-space services, four-space keys, `- item`).
func composeList(t *testing.T, file, service, key string) []string {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	in, listed := false, false
	for _, l := range strings.Split(string(raw), "\n") {
		switch {
		case l == "  "+service+":":
			in, listed = true, false
		case in && strings.HasPrefix(l, "  ") && !strings.HasPrefix(l, "   ") && strings.TrimSpace(l) != "":
			in, listed = false, false
		case in && l == "    "+key+":":
			listed = true
		case in && listed && strings.HasPrefix(l, "      - "):
			out = append(out, strings.TrimPrefix(l, "      - "))
		case in && listed && !strings.HasPrefix(l, "      "):
			listed = false
		}
	}
	return out
}

// FIX-2491 second round (review #2548 P3-1): a key file in the way with no configuration is refused before a byte is written, as the token and the certificate are.
func TestAKeyFileAloneInTheWayIsRefusedAndNothingIsWritten(t *testing.T) {
	c := newCI(t)
	if err := os.WriteFile(filepath.Join(c.dir, "tls.key"), []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errb := c.run(c.args())
	if code == 0 || !strings.Contains(errb, "tls.key") {
		t.Fatalf("a key in the way: exit %d %q", code, errb)
	}
	for _, f := range []string{"config.json", "token", "tls.crt", "lock", "roots"} { // not even the directories of a first start
		if _, err := os.Stat(filepath.Join(c.dir, f)); err == nil {
			t.Errorf("%s was made beside a refused first start", f)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(c.dir, "tls.key")); string(b) != "mine" {
		t.Error("the key in the way was overwritten")
	}
}

// FIX-2491 second round (review #2548 P3-2): --renew-cert makes a new certificate and key and changes nothing else: the token and the configuration stay byte for byte.
func TestRenewCertMakesANewPairAndKeepsTheTokenAndTheConfiguration(t *testing.T) {
	c := newCI(t)
	if code, _, e := c.run(c.args()); code != 0 {
		t.Fatalf("first start: %s", e)
	}
	read := func(f string) string { b, _ := os.ReadFile(filepath.Join(c.dir, f)); return string(b) }
	oldCert, oldKey, tok, cfg := read("tls.crt"), read("tls.key"), read("token"), read("config.json")
	var out, errb bytes.Buffer
	if code := runContainerInit([]string{"--config", filepath.Join(c.dir, "config.json"), "--renew-cert"}, &out, &errb, ciNow.Add(time.Hour)); code != 0 {
		t.Fatalf("renew: exit %d %s", code, errb.String())
	}
	if read("tls.crt") == oldCert || read("tls.key") == oldKey {
		t.Error("the certificate or its key did not change")
	}
	if read("token") != tok || read("config.json") != cfg {
		t.Error("the token or the configuration changed")
	}
	for f, want := range map[string]os.FileMode{"tls.crt": 0o640, "tls.key": 0o600} {
		if fi, _ := os.Stat(filepath.Join(c.dir, f)); fi.Mode().Perm() != want {
			t.Errorf("%s is %v, want %v", f, fi.Mode().Perm(), want)
		}
	}
	pair, err := tls.X509KeyPair([]byte(read("tls.crt")), []byte(read("tls.key")))
	if err != nil {
		t.Fatalf("the new pair does not match: %v", err)
	}
	if cert, _ := x509.ParseCertificate(pair.Certificate[0]); len(cert.IPAddresses) != 1 || cert.IPAddresses[0].String() != "10.30.0.2" {
		t.Errorf("the new certificate is for %v", cert.IPAddresses)
	}
	if !strings.Contains(out.String(), "docker compose restart cirak") {
		t.Errorf("the log does not say to restart: %s", out.String())
	}
	if entries, _ := os.ReadDir(c.dir); func() bool {
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".new") {
				return true
			}
		}
		return false
	}() {
		t.Error("a temporary file was left")
	}
	// no configuration: nothing to renew, and no file made
	c2 := newCI(t)
	errb.Reset()
	if code := runContainerInit([]string{"--config", filepath.Join(c2.dir, "config.json"), "--renew-cert"}, &out, &errb, ciNow); code == 0 || !strings.Contains(errb.String(), "the first start was not done") {
		t.Errorf("renew with no configuration: %q", errb.String())
	}
	if _, err := os.Stat(filepath.Join(c2.dir, "tls.crt")); err == nil {
		t.Error("a certificate was made with no configuration")
	}
}

// FIX-2491-3 (review #2563 P2-1): a failed --renew-cert never leaves a MISMATCHED pair. Both new files are written beside the old ones first and checked to be a pair; only then are both renamed.
// An obstacle in the way of either temporary file leaves the old key and the old certificate exactly as they were, whichever of the two is blocked.
func TestAFailedRenewalLeavesTheOldPairAsItWasWhicheverTemporaryFileIsBlocked(t *testing.T) {
	for _, blocked := range []string{"tls.crt.new", "tls.key.new"} {
		c := newCI(t)
		if code, _, e := c.run(c.args()); code != 0 {
			t.Fatalf("first start: %s", e)
		}
		read := func(f string) string { b, _ := os.ReadFile(filepath.Join(c.dir, f)); return string(b) }
		oldCert, oldKey := read("tls.crt"), read("tls.key")
		// the obstacle: a directory with something in it where the temporary file would be made (the first removal of a stale file cannot remove it)
		if err := os.MkdirAll(filepath.Join(c.dir, blocked, "x"), 0o755); err != nil {
			t.Fatal(err)
		}
		var out, errb bytes.Buffer
		if code := runContainerInit([]string{"--config", filepath.Join(c.dir, "config.json"), "--renew-cert"}, &out, &errb, ciNow.Add(time.Hour)); code == 0 {
			t.Fatalf("%s: the renewal succeeded with an obstacle in the way", blocked)
		}
		if read("tls.crt") != oldCert || read("tls.key") != oldKey {
			t.Errorf("%s blocked: the pair on disk changed (key changed %v, certificate changed %v)", blocked, read("tls.key") != oldKey, read("tls.crt") != oldCert)
		}
		if _, err := tls.X509KeyPair([]byte(read("tls.crt")), []byte(read("tls.key"))); err != nil {
			t.Errorf("%s blocked: what is on disk is not a pair: %v", blocked, err)
		}
		other := map[string]string{"tls.crt.new": "tls.key.new", "tls.key.new": "tls.crt.new"}[blocked]
		if _, err := os.Stat(filepath.Join(c.dir, other)); err == nil {
			t.Errorf("%s blocked: the other temporary file %s was left", blocked, other)
		}
	}
	// a stale temporary file of an earlier failed run is replaced, and extra arguments are refused
	c := newCI(t)
	if code, _, e := c.run(c.args()); code != 0 {
		t.Fatalf("first start: %s", e)
	}
	if err := os.WriteFile(filepath.Join(c.dir, "tls.key.new"), []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if code := runContainerInit([]string{"--config", filepath.Join(c.dir, "config.json"), "--renew-cert"}, &out, &errb, ciNow.Add(time.Hour)); code != 0 {
		t.Fatalf("a stale temporary file stopped the renewal: %s", errb.String())
	}
	if _, err := os.Stat(filepath.Join(c.dir, "tls.key.new")); err == nil {
		t.Error("a temporary file was left after a successful renewal")
	}
	errb.Reset()
	if code := runContainerInit([]string{"--config", filepath.Join(c.dir, "config.json"), "--renew-cert", "extra"}, &out, &errb, ciNow); code == 0 {
		t.Error("an extra argument was accepted with --renew-cert")
	}
}
