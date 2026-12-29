package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/security"
)

// DOCKER-3 (task #2488, ADR-038 A17 4.2): the first start of Cirak in a container. `cirak container-init` runs once, in a one-shot service with the config volume mounted writable, and writes:
// the minimal configuration (remote TLS mode on a private address, a named principal, the token's end, the writer's lock directory, and, only when asked, the workspace part), a connector
// token in a 0600 file that it NEVER prints, and a self-signed certificate for the private address. It never overwrites a file and does nothing the second time. It starts nothing.

const containerInitUsage = `usage: cirak container-init --config FILE --renew-cert
       cirak container-init --config FILE --token-file FILE --tls-cert FILE --tls-key FILE --lock-dir DIR --listen IP:PORT --public-origin https://HOST --principal NAME
                            [--valid-for 168h] [--with-workspaces --templates FILE --state-dir DIR --artifact-dir DIR --docker-host unix:///SOCKET --daemon-uid UID]

EXPERIMENTAL (ADR-038 A17). The first start of Cirak in a container: writes the configuration, a connector token (0600, never printed) and a certificate for the private address, once.
`

func runContainerInit(args []string, stdout, stderr io.Writer, now time.Time) int {
	fs := flag.NewFlagSet("container-init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, containerInitUsage) }
	cfgPath := fs.String("config", "", "the configuration file to write")
	tokenFile := fs.String("token-file", "", "the connector token file to write (0600)")
	certFile := fs.String("tls-cert", "", "the certificate file to write")
	keyFile := fs.String("tls-key", "", "the certificate's key file to write (0600)")
	lockDir := fs.String("lock-dir", "", "the writer's lock directory")
	listen := fs.String("listen", "", "the private address Cirak listens on")
	origin := fs.String("public-origin", "", "the HTTPS origin the person reaches")
	principal := fs.String("principal", "", "the named principal of the token")
	validFor := fs.Duration("valid-for", 168*time.Hour, "how long the token lives (at most 168h)")
	renew := fs.Bool("renew-cert", false, "make a new certificate and key for the address the configuration names, in the files it names, and change nothing else (the token stays)")
	withWS := fs.Bool("with-workspaces", false, "also write the workspace part (needs the templates file the operator made)")
	templates := fs.String("templates", "", "the workspaces templates file (with --with-workspaces)")
	stateDir := fs.String("state-dir", "", "workspace.state_dir (with --with-workspaces)")
	artifactDir := fs.String("artifact-dir", "", "workspace.artifact_dir (with --with-workspaces)")
	dockerHost := fs.String("docker-host", "", "workspace.docker.host, the filter's socket (with --with-workspaces)")
	daemonUID := fs.Uint("daemon-uid", 0, "workspace.docker.daemon_uid, the uid of the Docker daemon behind the filter (with --with-workspaces; D189: yours to say, never the filter's)")
	if len(args) > 0 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help") {
		fmt.Fprint(stdout, containerInitUsage)
		return 0
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	fail := func(format string, a ...any) int {
		fmt.Fprintf(stderr, "container-init: "+format+"\n", a...)
		return 1
	}
	if *renew {
		if *cfgPath == "" || !filepath.IsAbs(*cfgPath) || filepath.Clean(*cfgPath) != *cfgPath || fs.NArg() != 0 {
			return fail("--renew-cert needs --config, an absolute clean path, and nothing else")
		}
		return renewCert(*cfgPath, stdout, fail, now)
	}
	paths := map[string]string{"--config": *cfgPath, "--token-file": *tokenFile, "--tls-cert": *certFile, "--tls-key": *keyFile, "--lock-dir": *lockDir}
	if *withWS {
		paths["--templates"], paths["--state-dir"], paths["--artifact-dir"] = *templates, *stateDir, *artifactDir
	}
	for name, p := range paths {
		if p == "" || !filepath.IsAbs(p) || filepath.Clean(p) != p {
			return fail("%s must be an absolute, clean path", name)
		}
	}
	if fs.NArg() != 0 {
		fmt.Fprint(stderr, containerInitUsage)
		return 2
	}
	if _, err := os.Lstat(*cfgPath); err == nil {
		fmt.Fprintf(stdout, "container-init: %s is already there: the first start was done, nothing is changed. Look at the connector's values with: docker compose exec cirak cirak connect\n", *cfgPath)
		return 0
	}
	// everything the daemon would refuse is refused before a byte is written
	if err := security.ValidateListen(*listen, true); err != nil {
		return fail("--listen: %v", err)
	}
	host, _, _ := net.SplitHostPort(*listen)
	ip := net.ParseIP(host)
	if ip == nil {
		return fail("--listen must be an IP address")
	}
	if *validFor <= 0 || *validFor > 168*time.Hour {
		return fail("--valid-for must be within 168h")
	}
	expires := now.Add(*validFor).UTC()
	rootsDir := filepath.Join(filepath.Dir(*lockDir), "roots")
	if _, err := security.NewRemoteWithMaxLifetime(*origin, *principal, expires, 168*time.Hour); err != nil {
		return fail("--public-origin, --principal: %v", err)
	}
	if *withWS {
		if fi, err := os.Stat(*templates); err != nil || !fi.Mode().IsRegular() {
			return fail("--templates: %s is not a file: make the workspaces.json of your templates first (it names the images, which only you choose)", *templates)
		}
		if *daemonUID == 0 || *daemonUID > 1<<31-1 {
			return fail("--daemon-uid must be the uid of the Docker daemon behind the filter (above 0): the operator says it, the filter's own word is never taken")
		}
		if *dockerHost == "" || len(*dockerHost) < 8 || (*dockerHost)[:7] != "unix://" {
			return fail("--docker-host must be a unix:// socket path")
		}
	}
	for _, p := range []string{*tokenFile, *certFile, *keyFile} {
		if _, err := os.Lstat(p); err == nil {
			return fail("%s is there but the configuration is not: nothing is overwritten; move it away or remove it, and run this again", p)
		}
	}
	// the token, the certificate and its key
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return fail("no randomness: %v", err)
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	certPEM, keyPEM, err := selfSigned(ip, now)
	if err != nil {
		return fail("certificate: %v", err)
	}
	m := map[string]any{
		"server": map[string]any{"listen": *listen, "public_origin": *origin, "principal": *principal, "tls": map[string]any{"cert_file": *certFile, "key_file": *keyFile}},
		"token":  map[string]any{"file": *tokenFile, "expires": expires.Format(time.RFC3339)},
		"writer": map[string]any{"lock_dir": *lockDir},
		"acl":    map[string]any{"roots": []string{rootsDir}}, // the start refuses a configuration with no allowed roots (FIX-2491 P1-2): one empty directory of its own, no session is under it
		"limits": map[string]any{"token_max_lifetime": tokenMaxLife},
	}
	if *withWS {
		m["workspace"] = map[string]any{"provider": "docker", "templates_file": *templates, "state_dir": *stateDir, "artifact_dir": *artifactDir,
			"docker": map[string]any{"host": *dockerHost, "mode": "filtered", "daemon_uid": fmt.Sprint(*daemonUID)}}
	}
	cfg, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fail("%v", err)
	}
	if _, err := config.Parse(cfg); err != nil {
		return fail("the configuration it would write is not accepted by the program's own parser: %v", err)
	}
	dirs := []string{*lockDir, rootsDir}
	if *withWS {
		dirs = append(dirs, *artifactDir) // the Bridge writes artifacts there (the state volume the Bridge owns): made here, with the user that will use it
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fail("%v", err)
		}
	}
	for _, f := range []struct {
		path string
		data []byte
		mode os.FileMode
	}{{*keyFile, keyPEM, 0o600}, {*certFile, certPEM, 0o640}, {*tokenFile, []byte(token + "\n"), 0o600}, {*cfgPath, append(cfg, '\n'), 0o600}} {
		if err := createExclusive(f.path, f.data, f.mode); err != nil {
			return fail("%v", err)
		}
	}
	fmt.Fprintf(stdout, "container-init: first start done. Wrote %s, %s, %s and %s; the connector token is in %s and is not printed here.\n", *cfgPath, *certFile, *keyFile, *lockDir, *tokenFile)
	fmt.Fprintf(stdout, "container-init: the token ends %s. The connector's values: docker compose exec cirak cirak connect. The page to open is the proxy's, on the host's loopback port.\n", expires.Format(time.RFC3339))
	fmt.Fprintf(stdout, "container-init: to renew the token before that day: docker compose run --rm --no-deps cirak-init token rotate --config %s && docker compose restart cirak\n", *cfgPath)
	return 0
}

// selfSigned makes a certificate for one private IP, valid from now for a year, and its ECDSA key, both PEM.
func selfSigned(ip net.IP, now time.Time) (certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return nil, nil, err
	}
	tpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "cirak " + ip.String()}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(365 * 24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IPAddresses: []net.IP{ip}, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	kb, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), nil
}

const containerHealthUsage = "usage: cirak container-health --addr IP:PORT --cert FILE\n\nEXPERIMENTAL (ADR-038 A17). Healthy (exit 0) when the Bridge's listener answers a TLS handshake with exactly the certificate in FILE.\n"

// runContainerHealth is the container's health check (the image has no shell and no curl): a TLS handshake with the certificate container-init made, pinned. It sends no request.
func runContainerHealth(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("container-health", flag.ContinueOnError)
	fs.SetOutput(stderr)
	addr := fs.String("addr", "", "the Bridge's address (IP:PORT)")
	certFile := fs.String("cert", "", "the certificate file container-init wrote")
	if len(args) > 0 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help") {
		fmt.Fprint(stdout, containerHealthUsage)
		return 0
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *addr == "" || *certFile == "" || !filepath.IsAbs(*certFile) || fs.NArg() != 0 {
		fmt.Fprint(stderr, containerHealthUsage)
		return 2
	}
	host, _, err := net.SplitHostPort(*addr)
	if err != nil || net.ParseIP(host) == nil {
		fmt.Fprint(stderr, containerHealthUsage)
		return 2
	}
	pemBytes, err := os.ReadFile(*certFile)
	if err != nil {
		fmt.Fprintln(stderr, "container-health:", err)
		return 1
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemBytes) {
		fmt.Fprintln(stderr, "container-health: the certificate file holds no certificate")
		return 1
	}
	d := &net.Dialer{Timeout: 3 * time.Second}
	c, err := tls.DialWithDialer(d, "tcp", *addr, &tls.Config{RootCAs: pool, ServerName: host, MinVersion: tls.VersionTLS12})
	if err != nil {
		fmt.Fprintln(stderr, "container-health:", err)
		return 1
	}
	_ = c.Close()
	return 0
}

// renewCert makes a new self-signed certificate and key for the address the configuration names (server.listen), into the files it names (server.tls.cert_file and key_file), and changes
// nothing else: the token and the configuration stay (FIX-2491 second round, review #2548 P3-2: a person renewed the certificate by removing the config volume, which also removed the token).
// **Both new files are written beside the old ones first, and checked to be a pair; only then are both renamed over them.** So an obstacle in the way of either temporary file, a full disk or
// a mismatched pair leaves the old key and the old certificate exactly as they were (FIX-2491-3, review #2563 P2-1). What remains is the window between the two renames: two system calls, in
// which a crash would leave the new key beside the old certificate; the command then exits non-zero or not at all, the running Bridge is unaffected, and running the command again repairs
// it. The key is 0600 and the certificate 0640 as the first start made them.
func renewCert(cfgPath string, stdout io.Writer, fail func(string, ...any) int, now time.Time) int {
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return fail("--renew-cert: %s is not there: the first start was not done (run it without --renew-cert)", cfgPath)
	}
	f, err := config.Parse(raw)
	if err != nil {
		return fail("--renew-cert: the configuration is not accepted: %v", err)
	}
	host, _, _ := net.SplitHostPort(f.Values["server.listen"].Str)
	ip := net.ParseIP(host)
	certPath, keyPath := f.Values["server.tls.cert_file"].Str, f.Values["server.tls.key_file"].Str
	if ip == nil || certPath == "" || keyPath == "" || !filepath.IsAbs(certPath) || !filepath.IsAbs(keyPath) {
		return fail("--renew-cert: the configuration names no listen address or no certificate and key files")
	}
	certPEM, keyPEM, err := selfSigned(ip, now)
	if err != nil {
		return fail("certificate: %v", err)
	}
	if _, err := tls.X509KeyPair(certPEM, keyPEM); err != nil {
		return fail("--renew-cert: the new certificate and key are not a pair: %v", err)
	}
	type pending struct {
		tmp, final string
		data       []byte
		mode       os.FileMode
	}
	files := []pending{{keyPath + ".new", keyPath, keyPEM, 0o600}, {certPath + ".new", certPath, certPEM, 0o640}}
	cleanup := func() {
		for _, p := range files {
			_ = os.Remove(p.tmp)
		}
	}
	for _, p := range files { // 1. both temporary files, before anything is changed
		_ = os.Remove(p.tmp) // a stale one of an earlier failed run
		if err := createExclusive(p.tmp, p.data, p.mode); err != nil {
			cleanup()
			return fail("%v", err)
		}
	}
	for _, p := range files { // 2. then both renames
		if err := os.Rename(p.tmp, p.final); err != nil {
			cleanup()
			return fail("%v", err)
		}
	}
	fmt.Fprintf(stdout, "container-init: a new certificate for %s was written to %s and its key to %s; the token and the configuration are unchanged. Restart the Bridge to use it: docker compose restart cirak\n", ip, certPath, keyPath)
	return 0
}
