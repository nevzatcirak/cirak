package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/config"
)

// DOCKER-3 (task #2488, ADR-038 A17 4.2): the first start of Cirak in a container. `cirak container-init` writes the minimal configuration, a connector token in a 0600 file (never printed) and
// a certificate for the private address, once, and never overwrites anything.

// the program checks the token's end against the real clock, so the test starts the first start a moment ago, in whole seconds
var ciNow = time.Now().UTC().Truncate(time.Second).Add(-time.Minute)

type ci struct {
	t   *testing.T
	dir string
}

func newCI(t *testing.T) *ci { return &ci{t: t, dir: t.TempDir()} }

func (c *ci) args(extra ...string) []string {
	a := []string{"--config", filepath.Join(c.dir, "config.json"), "--token-file", filepath.Join(c.dir, "token"), "--tls-cert", filepath.Join(c.dir, "tls.crt"), "--tls-key", filepath.Join(c.dir, "tls.key"),
		"--lock-dir", filepath.Join(c.dir, "lock"), "--listen", "10.30.0.2:8443", "--public-origin", "https://cirak.example.com", "--principal", "owner"}
	return append(a, extra...)
}

func (c *ci) run(args []string) (int, string, string) {
	var out, errb bytes.Buffer
	code := runContainerInit(args, &out, &errb, ciNow)
	return code, out.String(), errb.String()
}

func TestTheFirstStartWritesTheMinimalConfigurationTheTokenAndTheCertificateAndPrintsNoToken(t *testing.T) {
	c := newCI(t)
	code, out, errb := c.run(c.args())
	if code != 0 {
		t.Fatalf("exit %d: %s %s", code, out, errb)
	}
	tok, err := os.ReadFile(filepath.Join(c.dir, "token"))
	if err != nil || len(strings.TrimSpace(string(tok))) < 40 {
		t.Fatalf("token: %q %v", tok, err)
	}
	if strings.Contains(out+errb, strings.TrimSpace(string(tok))) {
		t.Error("the token is in the output")
	}
	for _, f := range []string{"config.json", "token", "tls.crt", "tls.key"} {
		fi, err := os.Stat(filepath.Join(c.dir, f))
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		want := os.FileMode(0o600)
		if f == "tls.crt" {
			want = 0o640 // the certificate is public; the configuration is 0600, the only mode the loader accepts (FIX-2491 P1-1)
		}
		if fi.Mode().Perm() != want {
			t.Errorf("%s is %v, want %v", f, fi.Mode().Perm(), want)
		}
	}
	// the configuration is one the program's own parser accepts, with the keys of remote mode and the token's end
	raw, _ := os.ReadFile(filepath.Join(c.dir, "config.json"))
	f, err := config.Parse(raw)
	if err != nil {
		t.Fatalf("the written configuration is not accepted: %v\n%s", err, raw)
	}
	for k, want := range map[string]string{"server.listen": "10.30.0.2:8443", "server.public_origin": "https://cirak.example.com", "server.principal": "owner",
		"server.tls.cert_file": filepath.Join(c.dir, "tls.crt"), "server.tls.key_file": filepath.Join(c.dir, "tls.key"), "token.file": filepath.Join(c.dir, "token")} {
		if f.Values[k].Str != want {
			t.Errorf("%s = %q, want %q", k, f.Values[k].Str, want)
		}
	}
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	if exp, _ := m["token"].(map[string]any)["expires"].(string); exp != ciNow.Add(168*time.Hour).Format(time.RFC3339) {
		t.Errorf("token.expires = %q, want a week after the start", exp)
	}
	// the certificate is for the private address, made now, for a year, and its key is the key file's
	pc, _ := os.ReadFile(filepath.Join(c.dir, "tls.crt"))
	pk, _ := os.ReadFile(filepath.Join(c.dir, "tls.key"))
	pair, err := tls.X509KeyPair(pc, pk)
	if err != nil {
		t.Fatalf("certificate and key do not pair: %v", err)
	}
	cert, _ := x509.ParseCertificate(pair.Certificate[0])
	if len(cert.IPAddresses) != 1 || cert.IPAddresses[0].String() != "10.30.0.2" || cert.NotAfter.Sub(cert.NotBefore) < 300*24*time.Hour {
		t.Errorf("certificate: %v %v..%v", cert.IPAddresses, cert.NotBefore, cert.NotAfter)
	}
	if blk, _ := pem.Decode(pk); blk == nil || !strings.Contains(blk.Type, "PRIVATE KEY") {
		t.Error("the key is not a PEM private key")
	}
	if !strings.Contains(out, "token rotate --config "+filepath.Join(c.dir, "config.json")) || !strings.Contains(out, "docker compose restart cirak") {
		t.Errorf("the log does not say how the token is renewed:\n%s", out)
	}
	if !strings.Contains(out, "docker compose exec cirak cirak connect") || !strings.Contains(out, filepath.Join(c.dir, "token")) {
		t.Errorf("the log does not say what to do next:\n%s", out)
	}
}

func TestTheFirstStartIsDoneOnceAndChangesNothingTheSecondTime(t *testing.T) {
	c := newCI(t)
	if code, _, e := c.run(c.args()); code != 0 {
		t.Fatalf("first: %s", e)
	}
	before := map[string]string{}
	for _, f := range []string{"config.json", "token", "tls.crt", "tls.key"} {
		b, _ := os.ReadFile(filepath.Join(c.dir, f))
		before[f] = string(b)
	}
	code, out, _ := c.run(c.args())
	if code != 0 || !strings.Contains(out, "already") {
		t.Errorf("second run: %d %q", code, out)
	}
	for f, want := range before {
		if got, _ := os.ReadFile(filepath.Join(c.dir, f)); string(got) != want {
			t.Errorf("%s changed on the second run", f)
		}
	}
}

func TestTheFirstStartNeverOverwritesAFileThatIsThereWithoutAConfiguration(t *testing.T) {
	for _, f := range []string{"token", "tls.crt", "tls.key"} {
		c := newCI(t)
		if err := os.WriteFile(filepath.Join(c.dir, f), []byte("mine"), 0o600); err != nil {
			t.Fatal(err)
		}
		code, _, errb := c.run(c.args())
		if code == 0 || !strings.Contains(errb, f) {
			t.Errorf("%s: exit %d %q", f, code, errb)
		}
		if b, _ := os.ReadFile(filepath.Join(c.dir, f)); string(b) != "mine" {
			t.Errorf("%s was overwritten", f)
		}
		if _, err := os.Stat(filepath.Join(c.dir, "config.json")); err == nil {
			t.Errorf("%s: a configuration was written beside a file that was in the way", f)
		}
		for _, other := range []string{"token", "tls.crt", "tls.key"} { // no half of a first start is left behind
			if _, err := os.Stat(filepath.Join(c.dir, other)); err == nil && other != f {
				t.Errorf("%s in the way: %s was written all the same", f, other)
			}
		}
	}
}

func TestTheFirstStartRefusesWhatTheDaemonWouldRefuse(t *testing.T) {
	for name, extra := range map[string][]string{
		"a wildcard address":  {"--listen", "0.0.0.0:8443"},
		"a public address":    {"--listen", "8.8.8.8:8443"},
		"a name":              {"--listen", "cirak:8443"},
		"a plain origin":      {"--public-origin", "http://cirak.example.com"},
		"an origin with path": {"--public-origin", "https://cirak.example.com/x"},
		"no principal":        {"--principal", ""},
		"a long life":         {"--valid-for", "9999h"},
		"a relative path":     {"--token-file", "token"},
	} {
		c := newCI(t)
		code, _, errb := c.run(c.args(extra...))
		if code == 0 {
			t.Errorf("%s: accepted", name)
		}
		if errb == "" {
			t.Errorf("%s: no reason", name)
		}
		if _, err := os.Stat(filepath.Join(c.dir, "config.json")); err == nil {
			t.Errorf("%s: a configuration was written", name)
		}
		if _, err := os.Stat(filepath.Join(c.dir, "token")); err == nil && name != "a relative path" {
			t.Errorf("%s: a token was written before the refusal", name)
		}
	}
}

func TestTheWorkspacePartIsWrittenOnlyWithTheTemplatesTheOperatorGave(t *testing.T) {
	c := newCI(t)
	tpl := filepath.Join(c.dir, "workspaces.json")
	extra := []string{"--with-workspaces", "--templates", tpl, "--state-dir", "/var/lib/cirak/ws", "--artifact-dir", filepath.Join(c.dir, "art"), "--docker-host", "unix:///run/cirak-filter/docker.sock", "--daemon-uid", "1005"}
	if code, _, errb := c.run(c.args(extra...)); code == 0 || !strings.Contains(errb, "workspaces.json") {
		t.Errorf("with no templates file: %d %q", code, errb)
	}
	if _, err := os.Stat(filepath.Join(c.dir, "config.json")); err == nil {
		t.Fatal("a configuration was written without the templates file")
	}
	if err := os.WriteFile(tpl, []byte(`{"formatVersion":2,"templates":{}}`), 0o640); err != nil {
		t.Fatal(err)
	}
	if code, _, errb := c.run(c.args(extra...)); code != 0 {
		t.Fatalf("with the templates file: %s", errb)
	}
	raw, _ := os.ReadFile(filepath.Join(c.dir, "config.json"))
	f, err := config.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"workspace.provider": "docker", "workspace.docker.mode": "filtered", "workspace.docker.host": "unix:///run/cirak-filter/docker.sock",
		"workspace.state_dir": "/var/lib/cirak/ws", "workspace.templates_file": tpl, "workspace.docker.daemon_uid": "1005"} {
		if f.Values[k].Str != want {
			t.Errorf("%s = %q, want %q", k, f.Values[k].Str, want)
		}
	}
	// without the flag, no workspace key at all: the Bridge starts with the host provider and nothing of Docker
	c2 := newCI(t)
	if code, _, _ := c2.run(c2.args()); code != 0 {
		t.Fatal("plain run failed")
	}
	raw2, _ := os.ReadFile(filepath.Join(c2.dir, "config.json"))
	if strings.Contains(string(raw2), "workspace") {
		t.Errorf("a plain first start wrote a workspace part: %s", raw2)
	}
}

// DOCKER-3: the container's health is a TLS handshake with the Bridge's own certificate, pinned: the one thing the image can do without a shell or curl.
func TestTheContainerHealthIsAHandshakeWithThePinnedCertificate(t *testing.T) {
	dir := t.TempDir()
	certPEM, keyPEM, err := selfSigned(net.ParseIP("127.0.0.1"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	certFile := filepath.Join(dir, "tls.crt")
	if err := os.WriteFile(certFile, certPEM, 0o640); err != nil {
		t.Fatal(err)
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{pair}})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = c.Read(make([]byte, 1)); c.Close() }()
		}
	}()
	var out, errb bytes.Buffer
	if code := runContainerHealth([]string{"--addr", ln.Addr().String(), "--cert", certFile}, &out, &errb); code != 0 {
		t.Fatalf("a healthy Bridge: %d %s", code, errb.String())
	}
	// another certificate on the same address is not the Bridge's: unhealthy
	otherCert, otherKey, _ := selfSigned(net.ParseIP("127.0.0.1"), time.Now())
	otherPair, _ := tls.X509KeyPair(otherCert, otherKey)
	ln2, _ := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{otherPair}})
	defer ln2.Close()
	go func() {
		for {
			c, err := ln2.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = c.Read(make([]byte, 1)); c.Close() }()
		}
	}()
	if code := runContainerHealth([]string{"--addr", ln2.Addr().String(), "--cert", certFile}, &out, &errb); code == 0 {
		t.Error("another certificate was taken for the Bridge's")
	}
	// nothing listens: unhealthy; a relative cert path or no address: usage
	dead := ln.Addr().String()
	ln.Close()
	if code := runContainerHealth([]string{"--addr", dead, "--cert", certFile}, &out, &errb); code == 0 {
		t.Error("a closed port was healthy")
	}
	if code := runContainerHealth([]string{"--addr", "127.0.0.1:1"}, &out, &errb); code != 2 {
		t.Errorf("no certificate: %d", code)
	}
}

// FIX-2491 second round: with the workspace part the init also makes the artifact directory the Bridge writes (the user that will use it makes it), 0700.
func TestTheArtifactDirectoryIsMadeWithTheWorkspacePartAndNotWithout(t *testing.T) {
	c := newCI(t)
	tpl := filepath.Join(c.dir, "workspaces.json")
	if err := os.WriteFile(tpl, []byte(`{"formatVersion":2,"templates":{}}`), 0o640); err != nil {
		t.Fatal(err)
	}
	art := filepath.Join(c.dir, "art")
	if code, _, e := c.run(c.args("--with-workspaces", "--templates", tpl, "--state-dir", filepath.Join(c.dir, "ws"), "--artifact-dir", art, "--docker-host", "unix:///run/cirak-filter/docker.sock", "--daemon-uid", "1005")); code != 0 {
		t.Fatalf("%s", e)
	}
	if fi, err := os.Stat(art); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Errorf("the artifact directory: %v %v", fi, err)
	}
	c2 := newCI(t)
	if code, _, _ := c2.run(c2.args()); code != 0 {
		t.Fatal("plain")
	}
	if _, err := os.Stat(filepath.Join(c2.dir, "art")); err == nil {
		t.Error("an artifact directory was made without the workspace part")
	}
}
