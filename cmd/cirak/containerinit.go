package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/security"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// DOCKER-3 (task #2488, ADR-038 A17 4.2): the first start of Cirak in a container. `cirak container-init` runs once, in a one-shot service with the config volume mounted writable, and writes:
// the minimal configuration (remote TLS mode on a private address, a named principal, the token's end, the writer's lock directory, and, only when asked, the workspace part), a connector
// token in a 0600 file that it NEVER prints, and a self-signed certificate for the private address. It never overwrites a file and does nothing the second time. It starts nothing.

const containerInitUsage = `usage: cirak container-init --config FILE --renew-cert
       cirak container-init --config FILE --set-apps-dir DIR
       cirak container-init --config FILE --set-uid-map "0 UID 1;1 SUB COUNT"
       cirak container-init --config FILE --token-file FILE --tls-cert FILE --tls-key FILE --lock-dir DIR --listen IP:PORT --public-origin https://HOST --principal NAME
                            [--valid-for 168h] [--with-workspaces --templates FILE --state-dir DIR --artifact-dir DIR [--apps-dir DIR] [--egress-proxy-image NAME@sha256:HEX] [--default-template NAME] [--uid-map "0 UID 1;1 SUB COUNT"] --docker-host unix:///SOCKET --daemon-uid UID]
                            [--with-console --console-listen IP:PORT --console-dir DIR --console-password-dir DIR --gate-secret-file FILE [--console-email EMAIL]]
                            [--projects-dir DIR --remote-allow ORG[,ORG...]]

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
	setUIDMap := fs.String("set-uid-map", "", "change workspace.docker.uid_map of the configuration that is there to the map the operator states (the lines of the daemon's /proc/<pid>/uid_map joined by ';'), and nothing else: what an upgrade of an older installation lacks (TRIAL-FIX-10)")
	setApps := fs.String("set-apps-dir", "", "change workspace.apps_dir of the configuration that is there to DIR (the directory of the parts of the new release), and nothing else")
	renew := fs.Bool("renew-cert", false, "make a new certificate and key for the address the configuration names, in the files it names, and change nothing else (the token stays)")
	withWS := fs.Bool("with-workspaces", false, "also write the workspace part (needs the templates file the operator made)")
	templates := fs.String("templates", "", "the workspaces templates file (with --with-workspaces)")
	stateDir := fs.String("state-dir", "", "workspace.state_dir (with --with-workspaces)")
	artifactDir := fs.String("artifact-dir", "", "workspace.artifact_dir (with --with-workspaces)")
	appsDir := fs.String("apps-dir", "", "workspace.apps_dir, the directory of Cirak's parts that `cirak workspace apps build` made, outside --state-dir (with --with-workspaces; empty: none)")
	egressImage := fs.String("egress-proxy-image", "", "workspace.egress_proxy_image, the image of the egress proxy pinned by digest (name@sha256:<64 hex>; with --with-workspaces): a template whose harness calls a model cannot be served without it")
	defaultTemplate := fs.String("default-template", "", "workspace.default_template, the template a cloned project's workspace is made from (with --with-workspaces; a name in the templates file): without it Chat's binding of a project is refused")
	uidMap := fs.String("uid-map", "", "workspace.docker.uid_map, the daemon's user map as the operator states it: the lines of the daemon's /proc/<pid>/uid_map joined by ';' (with --with-workspaces; D256: Cirak in a container cannot read it; empty: the map is read from /proc, as on a host)")
	claudeVersion := fs.String("claude-version", "", "harness.claude.versions, the ONE version of the person's own Claude Code that is in the parts (with --with-workspaces and --apps-dir; empty: the adapter stays off): the adapter then runs in single_user mode with harness.claude.command <apps-dir>/bin/claude; Cirak holds no Claude login or token")
	claudeHome := fs.String("claude-home", "/var/lib/cirak", "harness.claude.home: the home directory of the Bridge's user in the image (with --claude-version)")
	dockerHost := fs.String("docker-host", "", "workspace.docker.host, the filter's socket (with --with-workspaces)")
	daemonUID := fs.Uint("daemon-uid", 0, "workspace.docker.daemon_uid, the uid of the Docker daemon behind the filter (with --with-workspaces; D189: yours to say, never the filter's)")
	withConsole := fs.Bool("with-console", false, "also write the console part: the dashboard socket, the console's address, certificate, sockets, host, identity and the password sign-in directory (D188), and the gate's secret file")
	consoleListen := fs.String("console-listen", "", "the private address the console listens on (with --with-console)")
	consoleDir := fs.String("console-dir", "", "the directory the Bridge and the console share their sockets in (with --with-console)")
	consolePwDir := fs.String("console-password-dir", "", "console.password_dir: the 0700 directory of the password sign-in (with --with-console)")
	gateSecret := fs.String("gate-secret-file", "", "the console's gate secret file to write (0600; with --with-console)")
	consoleCert := fs.String("console-tls-cert", "", "the console's own certificate file to write (with --with-console: it is not the Bridge's, and the Bridge's key is never the console's)")
	consoleKey := fs.String("console-tls-key", "", "the console's own key file to write (0600; with --with-console)")
	consoleEmail := fs.String("console-email", "", "the e-mail of the console's one identity (with --with-console; default <principal>@cirak.invalid)")
	projectsDir := fs.String("projects-dir", "", "the directory of the projects' clones and registry (with --remote-allow)")
	remoteAllow := fs.String("remote-allow", "", "projects.remote_allow: the GitHub organisations projects may be onboarded from, comma separated (with --projects-dir)")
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
	if flagGiven(fs, "set-uid-map") { // TRIAL-FIX-10 (#3171): an installation made before D256 has no statement of the daemon's map; the upgrade states it, in the one key
		if *renew || fs.NFlag() != 2 || fs.NArg() != 0 || *cfgPath == "" || !filepath.IsAbs(*cfgPath) || filepath.Clean(*cfgPath) != *cfgPath {
			return fail("--set-uid-map needs --config, an absolute clean path, and nothing else")
		}
		return setUIDMapKey(*cfgPath, *setUIDMap, stdout, fail)
	}
	if setSeen := flagGiven(fs, "set-apps-dir"); setSeen { // DOCKER-8-2 (D240): follow the new parts directory of an upgraded image; it takes no other flag but --config
		if *renew || fs.NFlag() != 2 || fs.NArg() != 0 || *cfgPath == "" || !filepath.IsAbs(*cfgPath) || filepath.Clean(*cfgPath) != *cfgPath {
			return fail("--set-apps-dir needs --config, an absolute clean path, and nothing else")
		}
		return setAppsDir(*cfgPath, *setApps, stdout, fail)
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
	if *appsDir != "" { // DOCKER-8-2 (D240): the parts' directory is the operator's, read-only to every workspace; the Bridge refuses one in the state tree, so it is refused here before a byte is written
		switch p := *appsDir; {
		case !*withWS:
			return fail("--apps-dir is part of the workspace part: give --with-workspaces too")
		case !filepath.IsAbs(p) || filepath.Clean(p) != p || p == "/":
			return fail("--apps-dir must be an absolute, clean path")
		case p == *stateDir || strings.HasPrefix(p, *stateDir+"/") || strings.HasPrefix(*stateDir, p+"/"):
			return fail("--apps-dir must be outside --state-dir (the Bridge refuses a parts directory inside the state tree, or above it): build the parts in a directory of their own")
		}
	}
	if *uidMap != "" { // D256 (TRIAL-FIX-8): the statement is judged with the Bridge's own rules before a byte is written
		if !*withWS {
			return fail("--uid-map is part of the workspace part: give --with-workspaces too")
		}
		if _, err := docker.StatedUIDMap(*uidMap, uint32(*daemonUID)); err != nil {
			return fail("--uid-map: %v (the lines of the daemon's /proc/<pid>/uid_map joined by ';', and one of them maps id 0 to --daemon-uid)", err)
		}
	}
	if *claudeVersion != "" { // TRIAL-FIX-6 (#3122): the pin is one plain version, and the adapter needs the parts it runs from
		switch {
		case !*withWS || *appsDir == "":
			return fail("--claude-version needs --with-workspaces and --apps-dir: the Claude Code of the person is in the parts")
		case !claudeVersionRe.MatchString(*claudeVersion):
			return fail("--claude-version must be one version such as 2.1.4 (what `claude --version` says first)")
		case !filepath.IsAbs(*claudeHome) || filepath.Clean(*claudeHome) != *claudeHome || *claudeHome == "/":
			return fail("--claude-home must be an absolute, clean path")
		}
	}
	if fs.NArg() != 0 {
		fmt.Fprint(stderr, containerInitUsage)
		return 2
	}
	cp, perr := consoleAndProjectsParts(*withConsole, *consoleListen, *consoleDir, *consolePwDir, *gateSecret, *consoleEmail, *projectsDir, *remoteAllow, *listen, *principal, *consoleCert, *consoleKey, *certFile, *keyFile)
	if perr != nil {
		return fail("%v", perr)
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
	if !*withWS && (*egressImage != "" || *defaultTemplate != "") {
		return fail("--egress-proxy-image and --default-template are part of the workspace part: give --with-workspaces too")
	}
	if *withWS {
		if fi, err := os.Stat(*templates); err != nil || !fi.Mode().IsRegular() {
			return fail("--templates: %s is not a file: make the workspaces.json of your templates first (it names the images, which only you choose)", *templates)
		}
		// TRIAL-FIX-4: what the Bridge would refuse at its first start is refused here, at the first step, with the same words: a template that calls a model needs the egress proxy's image, and the
		// default template must be one of the file's
		if *egressImage != "" && !workspace.ValidEgressProxyImage(*egressImage) {
			return fail("--egress-proxy-image must be an image pinned by digest: name@sha256:<64 hex>")
		}
		tplRaw, rerr := os.ReadFile(*templates)
		if rerr != nil || len(tplRaw) > 1<<20 {
			return fail("--templates: %s cannot be read, or is over 1 MiB", *templates)
		}
		ts, perr := workspace.ParseTemplates(tplRaw)
		if perr != nil {
			return fail("--templates: %v", perr)
		}
		wsSet := workspace.Settings{Provider: "docker", EgressProxyImage: *egressImage, DefaultTemplate: *defaultTemplate}
		if cerr := workspace.CheckEgressProxy(wsSet, ts); cerr != nil {
			return fail("%v (container-init takes it as --egress-proxy-image)", cerr)
		}
		if cerr := workspace.CheckDefaultTemplate(wsSet, ts); cerr != nil {
			return fail("--default-template: %v", cerr)
		}
		if *daemonUID == 0 || *daemonUID > 1<<31-1 {
			return fail("--daemon-uid must be the uid of the Docker daemon behind the filter (above 0): the operator says it, the filter's own word is never taken")
		}
		if *dockerHost == "" || len(*dockerHost) < 8 || (*dockerHost)[:7] != "unix://" {
			return fail("--docker-host must be a unix:// socket path")
		}
	}
	inTheWay := []string{*tokenFile, *certFile, *keyFile}
	if cp.console {
		inTheWay = append(inTheWay, cp.gateSecret, cp.tlsCert, cp.tlsKey)
	}
	if cp.projectsDir != "" {
		inTheWay = append(inTheWay, cp.lifecycleFile())
	}
	for _, p := range inTheWay {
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
	certPEM, keyPEM, err := selfSignedFor([]net.IP{ip}, nil, now) // the Bridge's: its own address and nothing else
	if err != nil {
		return fail("certificate: %v", err)
	}
	var conCertPEM, conKeyPEM []byte
	if cp.console { // the console's own pair (FIX-2672, D204): its address, the host's loopback and localhost; the Bridge's key never reaches the console
		conCertPEM, conKeyPEM, err = selfSignedFor([]net.IP{cp.consoleIP, net.ParseIP("127.0.0.1")}, []string{"localhost"}, now)
		if err != nil {
			return fail("certificate: %v", err)
		}
	}
	m := map[string]any{
		"server": map[string]any{"listen": *listen, "public_origin": *origin, "principal": *principal, "tls": map[string]any{"cert_file": *certFile, "key_file": *keyFile}},
		"token":  map[string]any{"file": *tokenFile, "expires": expires.Format(time.RFC3339)},
		"writer": map[string]any{"lock_dir": *lockDir},
		"acl":    map[string]any{"roots": []string{rootsDir}}, // the start refuses a configuration with no allowed roots (FIX-2491 P1-2): one empty directory of its own, no session is under it
		"limits": map[string]any{"token_max_lifetime": tokenMaxLife},
	}
	if *withWS {
		ws := map[string]any{"provider": "docker", "templates_file": *templates, "state_dir": *stateDir, "artifact_dir": *artifactDir,
			"docker": map[string]any{"host": *dockerHost, "mode": "filtered", "daemon_uid": fmt.Sprint(*daemonUID)}}
		if *uidMap != "" {
			ws["docker"].(map[string]any)["uid_map"] = *uidMap // D256
		}
		if *appsDir != "" {
			ws["apps_dir"] = *appsDir
		}
		if *egressImage != "" {
			ws["egress_proxy_image"] = *egressImage
		}
		if *defaultTemplate != "" {
			ws["default_template"] = *defaultTemplate
		}
		m["workspace"] = ws
		if *claudeVersion != "" { // TRIAL-FIX-6 (#3122): the adapter is on, in single_user mode, with the command and the pin where the parts are; no login or token is written
			m["harness"] = map[string]any{"claude": map[string]any{"mode": claudeModeSingleUser, "command": filepath.Join(*appsDir, "bin", "claude"), "versions": *claudeVersion, "home": *claudeHome}}
		}
	}
	cp.addTo(m, *withWS)
	cfg, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fail("%v", err)
	}
	if _, err := config.Parse(cfg); err != nil {
		return fail("the configuration it would write is not accepted by the program's own parser: %v", err)
	}
	dirs := append([]string{*lockDir, rootsDir}, cp.dirs()...)
	if *withWS {
		dirs = append(dirs, *artifactDir) // the Bridge writes artifacts there (the state volume the Bridge owns): made here, with the user that will use it
	}
	// FIX-DOCKER6 (R-DOCKER6-D P3-1): a file whose directory is not there and will not be made here is refused BEFORE the first byte is written, so a refusal never leaves the token, the
	// certificate and the key behind (a second run would say "is there but the configuration is not")
	for _, p := range []string{*tokenFile, *certFile, *keyFile, *cfgPath, cp.gateSecret, cp.tlsCert, cp.tlsKey, cp.lifecycleFile()} {
		if p == "" || p == "/lifecycle.json" {
			continue
		}
		parent := filepath.Dir(p)
		madeHere := false
		for _, d := range dirs {
			madeHere = madeHere || parent == d || strings.HasPrefix(parent, d+"/") || strings.HasPrefix(d, parent+"/") // the directory, below it, or above it (made on the way)
		}
		if fi, err := os.Stat(parent); !madeHere && (err != nil || !fi.IsDir()) {
			return fail("the directory of %s is not there (%s): nothing is written", p, parent)
		}
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fail("%v", err)
		}
	}
	type outFile struct {
		path string
		data []byte
		mode os.FileMode
	}
	files := []outFile{{*keyFile, keyPEM, 0o600}, {*certFile, certPEM, 0o640}, {*tokenFile, []byte(token + "\n"), 0o600}}
	if cp.console { // the gate's secret: 32 random bytes in hex, a 0600 file that is never printed (the console reads it; nobody types it, the password sign-in is the way in)
		sec := make([]byte, 32)
		if _, err := rand.Read(sec); err != nil {
			return fail("no randomness: %v", err)
		}
		files = append(files, outFile{cp.gateSecret, []byte(hex.EncodeToString(sec) + "\n"), 0o600}, outFile{cp.tlsKey, conKeyPEM, 0o600}, outFile{cp.tlsCert, conCertPEM, 0o640})
	}
	if cp.projectsDir != "" { // onboarding is on only when the clone root is a lifecycle root with the mode onboard: the file says so, a 0600 file of the Bridge's own user
		lc, _ := json.Marshal(map[string]any{"roots": []map[string]any{{"path": filepath.Join(cp.projectsDir, "clones"), "modes": []string{"onboard"}}}})
		files = append(files, outFile{cp.lifecycleFile(), append(lc, '\n'), 0o600})
	}
	files = append(files, outFile{*cfgPath, append(cfg, '\n'), 0o600}) // the configuration last: it is what says the first start was done
	for _, f := range files {
		if err := createExclusive(f.path, f.data, f.mode); err != nil {
			return fail("%v", err)
		}
	}
	fmt.Fprintf(stdout, "container-init: first start done. Wrote %s, %s, %s and %s; the connector token is in %s and is not printed here.\n", *cfgPath, *certFile, *keyFile, *lockDir, *tokenFile)
	fmt.Fprintf(stdout, "container-init: the token ends %s. The connector's values: docker compose exec cirak cirak connect. The page to open is the proxy's, on the host's loopback port.\n", expires.Format(time.RFC3339))
	if cp.console {
		fmt.Fprintf(stdout, "container-init: the console is on the host's loopback (the port is CIRAK_CONSOLE_PORT in your .env): open https://localhost (port 443: the console's gate takes a host name with no port; another CIRAK_CONSOLE_PORT needs a proxy of yours that sends Host: localhost); your browser warns once about the certificate this first start made. The one-time setup code is in the log of the console: docker compose logs cirak-console. You set your own password with it.\n")
	}
	fmt.Fprintf(stdout, "container-init: to renew the token before that day: docker compose run --rm --no-deps cirak-init token rotate --config %s && docker compose restart cirak\n", *cfgPath)
	return 0
}

// selfSigned makes a certificate for one private IP, valid from now for a year, and its ECDSA key, both PEM.
func selfSigned(ip net.IP, now time.Time) (certPEM, keyPEM []byte, err error) {
	return selfSignedFor([]net.IP{ip}, nil, now)
}

// selfSignedFor is selfSigned for several addresses and names: the Bridge's, and with the console the console's, the host's loopback and localhost.
func selfSignedFor(ips []net.IP, dns []string, now time.Time) (certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return nil, nil, err
	}
	tpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "cirak " + ips[0].String()}, NotBefore: now.Add(-time.Hour), NotAfter: now.Add(365 * 24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, IPAddresses: ips, DNSNames: dns, BasicConstraintsValid: true}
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
	type pair struct {
		cert, key string
		ips       []net.IP
		dns       []string
	}
	pairs := []pair{{certPath, keyPath, []net.IP{ip}, nil}}                      // the Bridge's: its own address
	if ch, _, _ := net.SplitHostPort(f.Values["console.listen"].Str); ch != "" { // a console in the configuration has a pair of its own: its address, the loopback and localhost
		cip := net.ParseIP(ch)
		cc, ck := f.Values["console.tls_cert"].Str, f.Values["console.tls_key"].Str
		if cip == nil || cc == "" || ck == "" || !filepath.IsAbs(cc) || !filepath.IsAbs(ck) || cc == certPath || ck == keyPath {
			return fail("--renew-cert: the configuration's console has no certificate and key files of its own")
		}
		pairs = append(pairs, pair{cc, ck, []net.IP{cip, net.ParseIP("127.0.0.1")}, []string{"localhost"}})
	}
	type pending struct {
		tmp, final string
		data       []byte
		mode       os.FileMode
	}
	var files []pending
	for _, pr := range pairs {
		certPEM, keyPEM, err := selfSignedFor(pr.ips, pr.dns, now)
		if err != nil {
			return fail("certificate: %v", err)
		}
		if _, err := tls.X509KeyPair(certPEM, keyPEM); err != nil {
			return fail("--renew-cert: the new certificate and key are not a pair: %v", err)
		}
		files = append(files, pending{pr.key + ".new", pr.key, keyPEM, 0o600}, pending{pr.cert + ".new", pr.cert, certPEM, 0o640})
	}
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

// consoleProjectsParts is what the console and projects flags ask for, checked.
type consoleProjectsParts struct {
	console                               bool
	consoleIP                             net.IP
	consoleListen, dir, pwDir, gateSecret string
	tlsCert, tlsKey                       string
	email, user                           string
	projectsDir                           string
	remoteAllow                           []string
}

const (
	dashboardSock  = "dashboard.sock"
	projectsSock   = "projects.sock"
	workspacesSock = "workspaces.sock"
)

// lifecycleFile is where the first start writes the lifecycle roots: the clone root, with the mode onboard.
func (p consoleProjectsParts) lifecycleFile() string {
	return filepath.Join(p.projectsDir, "lifecycle.json")
}

// consoleAndProjectsParts checks the flags of the two optional parts before a byte is written. The console's part and the projects' are two switches; each is all of its flags or none.
func consoleAndProjectsParts(withConsole bool, listen, dir, pwDir, gateSecret, email, projectsDir, remoteAllow, bridgeListen, principal, conCert, conKey, bridgeCert, bridgeKey string) (consoleProjectsParts, error) {
	var p consoleProjectsParts
	abs := func(name, v string) error {
		if v == "" || !filepath.IsAbs(v) || filepath.Clean(v) != v {
			return fmt.Errorf("%s must be an absolute, clean path", name)
		}
		return nil
	}
	if withConsole {
		if err := security.ValidateListen(listen, true); err != nil {
			return p, fmt.Errorf("--console-listen: %v", err)
		}
		if listen == bridgeListen {
			return p, fmt.Errorf("--console-listen must not be the Bridge's address (--listen)")
		}
		host, _, _ := net.SplitHostPort(listen)
		p.consoleIP = net.ParseIP(host)
		for _, a := range []struct{ name, v string }{{"--console-dir", dir}, {"--console-password-dir", pwDir}, {"--gate-secret-file", gateSecret}, {"--console-tls-cert", conCert}, {"--console-tls-key", conKey}} {
			if err := abs(a.name, a.v); err != nil {
				return p, err
			}
		}
		if email == "" {
			email = principal + "@cirak.invalid"
		}
		if err := config.ValidateConsoleIdentity(config.ConsoleIdentity{User: principal, Email: email}); err != nil {
			return p, fmt.Errorf("--principal, --console-email: %v", err)
		}
		if conCert == conKey || conCert == bridgeCert || conCert == bridgeKey || conKey == bridgeCert || conKey == bridgeKey {
			return p, fmt.Errorf("--console-tls-cert and --console-tls-key must be files of their own: the console never shares a file with the Bridge's certificate and key")
		}
		p.console, p.consoleListen, p.dir, p.pwDir, p.gateSecret, p.email, p.user = true, listen, dir, pwDir, gateSecret, email, principal
		p.tlsCert, p.tlsKey = conCert, conKey
	} else if strings.Join([]string{listen, dir, pwDir, gateSecret, email, conCert, conKey}, "") != "" {
		return p, fmt.Errorf("--console-listen, --console-dir, --console-password-dir, --gate-secret-file, --console-email, --console-tls-cert and --console-tls-key need --with-console")
	}
	if projectsDir != "" || remoteAllow != "" {
		if err := abs("--projects-dir", projectsDir); err != nil {
			return p, err
		}
		if remoteAllow == "" {
			return p, fmt.Errorf("--projects-dir needs --remote-allow: the organisations projects may come from (nothing is onboarded from one that is not named)")
		}
		env := map[string]string{projects.EnvRemoteAllow: remoteAllow, projects.EnvCloneRoot: filepath.Join(projectsDir, "clones"), projects.EnvRegistryDir: filepath.Join(projectsDir, "registry")}
		pc, err := projects.FromEnv(func(k string) string { return env[k] })
		if err != nil || pc == nil || len(pc.RemoteAllow) == 0 {
			return p, fmt.Errorf("--remote-allow: %v", err)
		}
		p.remoteAllow, p.projectsDir = pc.RemoteAllow, projectsDir
	}
	return p, nil
}

// addTo writes the dashboard, console and projects parts into the configuration.
func (p consoleProjectsParts) addTo(m map[string]any, withWS bool) {
	if p.console {
		ident, _ := json.Marshal([]map[string]string{{"user": p.user, "email": p.email}})
		m["dashboard"] = map[string]any{"socket": filepath.Join(p.dir, dashboardSock)}
		con := map[string]any{"listen": p.consoleListen, "tls_cert": p.tlsCert, "tls_key": p.tlsKey, "socket": filepath.Join(p.dir, dashboardSock), "hosts": []string{"localhost"},
			"gate_secret_file": p.gateSecret, "allowed_identities": string(ident), "password_dir": p.pwDir} // the identities are a JSON text, as the environment gives them
		if p.projectsDir != "" {
			con["projects_socket"] = filepath.Join(p.dir, projectsSock)
		}
		if withWS { // DOCKER-7 (D201): the console's Start and Stop of a workspace; the gate is sure in a container (prodWorkspacesGate)
			con["workspaces_socket"] = filepath.Join(p.dir, workspacesSock)
		}
		m["console"] = con
	}
	if p.projectsDir != "" {
		m["lifecycle"] = map[string]any{"config_file": p.lifecycleFile()}
		m["projects"] = map[string]any{"remote_allow": p.remoteAllow, "clone_root": filepath.Join(p.projectsDir, "clones"), "registry_dir": filepath.Join(p.projectsDir, "registry")}
	}
}

// dirs are the directories the first start makes (0700): the password sign-in's, and the projects' clones and registry.
func (p consoleProjectsParts) dirs() []string {
	var d []string
	if p.console {
		d = append(d, p.pwDir)
	}
	if p.projectsDir != "" {
		d = append(d, filepath.Join(p.projectsDir, "clones"), filepath.Join(p.projectsDir, "registry"))
	}
	return d
}

// flagGiven says the flag was named on the command line (an empty value counts: it is then refused, not taken for "not given").
// claudeVersionRe is the pin of the person's Claude Code: one plain version, the first word `claude --version` says.
var claudeVersionRe = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

func flagGiven(fs *flag.FlagSet, name string) bool {
	given := false
	fs.Visit(func(f *flag.Flag) { given = given || f.Name == name })
	return given
}

// setAppsDir changes workspace.apps_dir of the configuration that is there (DOCKER-8-2, D240) and nothing else: the file is read as JSON, parsed by the program's own parser, the one value is set, the
// result is parsed again before it is written next to the file and renamed over it (the mode of the file stays), and a refusal leaves the file as it was. The directory is the operator's, built by
// `cirak workspace apps build`; it is never made here, and the Bridge's own rule (outside the state tree) is applied before a byte is written.
func setAppsDir(cfgPath, dir string, stdout io.Writer, fail func(string, ...any) int) int {
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return fail("--set-apps-dir: %s is not there: the first start was not done", cfgPath)
	}
	f, err := config.Parse(raw)
	if err != nil {
		return fail("--set-apps-dir: the configuration is not accepted: %v", err)
	}
	state, old := f.Values["workspace.state_dir"].Str, f.Values["workspace.apps_dir"].Str
	if f.Values["workspace.provider"].Str != "docker" || state == "" {
		return fail("--set-apps-dir: the configuration has no workspace part (workspace.provider docker, workspace.state_dir): there are no parts to follow")
	}
	switch {
	case dir == "" || !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || dir == "/":
		return fail("--set-apps-dir must be an absolute, clean path")
	case dir == state || strings.HasPrefix(dir, state+"/") || strings.HasPrefix(state, dir+"/"):
		return fail("--set-apps-dir must be outside workspace.state_dir (the Bridge refuses a parts directory inside the state tree, or above it)")
	}
	if dir == old {
		fmt.Fprintf(stdout, "container-init: workspace.apps_dir is already %s: nothing is changed\n", dir)
		return 0
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return fail("--set-apps-dir: the configuration is not a JSON object: %v", err)
	}
	ws, ok := m["workspace"].(map[string]any)
	if !ok {
		return fail("--set-apps-dir: the configuration has no workspace part")
	}
	ws["apps_dir"] = dir
	if h, ok := m["harness"].(map[string]any); ok { // TRIAL-FIX-6: the command of the adapter is in the parts: it follows them
		if c, ok := h["claude"].(map[string]any); ok && c["command"] != nil {
			c["command"] = filepath.Join(dir, "bin", "claude")
		}
	}
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fail("%v", err)
	}
	if _, err := config.Parse(out); err != nil {
		return fail("--set-apps-dir: the configuration it would write is not accepted by the program's own parser: %v", err)
	}
	fi, err := os.Stat(cfgPath)
	if err != nil {
		return fail("--set-apps-dir: %v", err)
	}
	tmp := cfgPath + ".new"
	_ = os.Remove(tmp) // a stale one of an earlier failed run
	if err := createExclusive(tmp, out, fi.Mode().Perm()); err != nil {
		return fail("%v", err)
	}
	if err := os.Rename(tmp, cfgPath); err != nil {
		_ = os.Remove(tmp)
		return fail("%v", err)
	}
	fmt.Fprintf(stdout, "container-init: workspace.apps_dir is now %s (it was %s): restart cirak so that it reads it\n", dir, old)
	return 0
}

// setUIDMapKey changes workspace.docker.uid_map of the configuration that is there (TRIAL-FIX-10) and nothing else, the way setAppsDir changes the parts directory: the file is read as JSON, the statement is
// judged with the Bridge's own rules (docker.StatedUIDMap: the lines, and id 0 to workspace.docker.daemon_uid), the result is parsed again before it is written next to the file and renamed over it, and a
// refusal leaves the file as it was. The same statement again changes nothing.
func setUIDMapKey(cfgPath, text string, stdout io.Writer, fail func(string, ...any) int) int {
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return fail("--set-uid-map: %s is not there: the first start was not done", cfgPath)
	}
	f, err := config.Parse(raw)
	if err != nil {
		return fail("--set-uid-map: the configuration is not accepted: %v", err)
	}
	if f.Values["workspace.provider"].Str != "docker" || f.Values["workspace.docker.mode"].Str != "filtered" || f.Values["workspace.docker.state_volume"].Str != "" {
		return fail("--set-uid-map: the configuration has no workspace part in the filtered bind mode: there is no daemon map to state")
	}
	daemon, err := strconv.ParseUint(f.Values["workspace.docker.daemon_uid"].Str, 10, 32)
	if err != nil || daemon == 0 {
		return fail("--set-uid-map: the configuration names no workspace.docker.daemon_uid")
	}
	if _, err := docker.StatedUIDMap(text, uint32(daemon)); err != nil {
		return fail("--set-uid-map: %v (the lines of the daemon's /proc/<pid>/uid_map joined by ';', and one of them maps id 0 to workspace.docker.daemon_uid)", err)
	}
	if f.Values["workspace.docker.uid_map"].Str == text {
		fmt.Fprintf(stdout, "container-init: workspace.docker.uid_map is already what you state: nothing is changed\n")
		return 0
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return fail("--set-uid-map: the configuration is not a JSON object: %v", err)
	}
	ws, _ := m["workspace"].(map[string]any)
	dk, _ := ws["docker"].(map[string]any)
	if dk == nil {
		return fail("--set-uid-map: the configuration has no workspace.docker part")
	}
	dk["uid_map"] = text
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fail("%v", err)
	}
	if _, err := config.Parse(out); err != nil {
		return fail("--set-uid-map: the configuration it would write is not accepted by the program's own parser: %v", err)
	}
	fi, err := os.Stat(cfgPath)
	if err != nil {
		return fail("--set-uid-map: %v", err)
	}
	tmp := cfgPath + ".new"
	_ = os.Remove(tmp)
	if err := createExclusive(tmp, out, fi.Mode().Perm()); err != nil {
		return fail("%v", err)
	}
	if err := os.Rename(tmp, cfgPath); err != nil {
		_ = os.Remove(tmp)
		return fail("%v", err)
	}
	fmt.Fprintf(stdout, "container-init: workspace.docker.uid_map is now stated: restart cirak so that it reads it\n")
	return 0
}
