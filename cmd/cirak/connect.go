package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/security"
)

// ADR-029 S4: `cirak connect`, the connector values screen and the opt-in Cloudflare quick tunnel helper
// (experimental). Everything with a side effect is injected: tests use a fake cloudflared, a fake service
// runner and temp files. The token is never printed unless --show-token is given on a terminal (or the operator
// answers yes at the prompt of a terminal), at most once per run; it is never in the config, argv, the tunnel
// environment, a log or an audit line.

// connectDeps is everything runConnect touches.
type connectDeps struct {
	svc           serviceDeps // the S3 runner, the restart guard and the output streams
	fileUID       uint32      // the owner the config file must have (the process user)
	environ       []string    // the process environment, for the config check and (filtered) the tunnel
	now           func() time.Time
	random        io.Reader
	inTTY, outTTY bool
	lookPath      func(string) (string, error)
	start         tunnelStarter
	hostTimeout   time.Duration
	// check runs `config check` on the written config and returns its output and exit code. Nil means the real
	// in-process check.
	check func(path string) (string, int)
	ctx   context.Context
}

const (
	connectTokenMaxLife = 168 * time.Hour
	defaultPrincipal    = "claude-chat"
	cloudflaredName     = "cloudflared"
	connectUsage        = `usage: cirak connect [--config path] [--show-token] [--tunnel cloudflared [--yes] [--force]]

Prints the values Claude Chat needs for a custom connector: the URL, the header, and where the token is. It never
prints the token unless you ask for it on a terminal (--show-token, or yes at the prompt).

  --tunnel cloudflared   EXPERIMENTAL (an experimental quick tunnel). Starts a Cloudflare quick tunnel
                         (cloudflared must be installed), reads its address, writes the remote-mode settings to the
                         config and restarts the Bridge. A third party terminates TLS and sees every request and
                         response; the address changes every time the tunnel starts. You are asked for consent in
                         the command's own words before anything starts.
  --yes                  answers the consent question yes (it never prints the token)
  --force                continue although an execution is in flight (the restart loses it)
`
)

type connectFlags struct {
	config    string
	tunnel    string
	showToken bool
	yes       bool
	force     bool
}

func parseConnectFlags(args []string, stderr io.Writer) (connectFlags, error) {
	var f connectFlags
	fs := flag.NewFlagSet("connect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&f.config, "config", "", "path of the config file (the default path is used when omitted)")
	fs.StringVar(&f.tunnel, "tunnel", "", "start a tunnel: only \"cloudflared\" (experimental)")
	fs.BoolVar(&f.showToken, "show-token", false, "print the token once (terminal only)")
	fs.BoolVar(&f.yes, "yes", false, "answer the consent question yes")
	fs.BoolVar(&f.force, "force", false, "continue although an execution is in flight")
	fs.Usage = func() { fmt.Fprint(stderr, connectUsage) }
	if err := fs.Parse(args); err != nil {
		return f, err
	}
	if fs.NArg() != 0 {
		return f, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	tunnelGiven := false
	fs.Visit(func(fl *flag.Flag) {
		if fl.Name == "tunnel" {
			tunnelGiven = true
		}
	})
	if tunnelGiven && f.tunnel != cloudflaredName {
		return f, fmt.Errorf("--tunnel supports only %q", cloudflaredName)
	}
	return f, nil
}

type connector struct {
	d     connectDeps
	f     connectFlags
	in    *bufio.Reader // the one reader of standard input, shared by every prompt
	shown bool          // the token was printed once in this run
}

func (c *connector) say(format string, a ...any) { fmt.Fprintf(c.d.svc.stdout, format+"\n", a...) }
func (c *connector) fail(format string, a ...any) int {
	fmt.Fprintf(c.d.svc.stderr, "connect: "+format+"\n", a...)
	return 1
}

func (c *connector) ask(prompt string) string {
	fmt.Fprint(c.d.svc.stdout, prompt)
	line, err := c.in.ReadString('\n')
	if err != nil {
		fmt.Fprintln(c.d.svc.stdout) // end of input: finish the prompt line (a terminal's Enter does it otherwise)
	}
	return strings.TrimSpace(line)
}

func yes(answer string) bool {
	a := strings.ToLower(answer)
	return a == "y" || a == "yes"
}

// runConnect is `cirak connect`. Exit codes: 0 success, 1 refusal or failure, 2 usage error.
func runConnect(args []string, d connectDeps) int {
	f, err := parseConnectFlags(args, d.svc.stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintln(d.svc.stderr, "connect:", err)
		return 2
	}
	c := &connector{d: d, f: f, in: bufio.NewReader(d.svc.stdin)}
	if f.showToken && !d.outTTY {
		return c.fail("--show-token needs standard output to be a terminal (a redirected output would put the token in a file); nothing was started")
	}
	scfg, err := d.svc.load(serveFlags{config: f.config})
	if err != nil {
		return c.fail("%v", err)
	}
	l, err := loadEffective(serveFlags{config: scfg.Path}, d.svc.getenv, d.fileUID, d.svc.home)
	if err != nil {
		return c.fail("%v", err)
	}
	env := l.res.Get
	if noConfig(l.path, f.config, envExplicit(env)) {
		fmt.Fprintln(d.svc.stderr, noConfigLine)
		return 1
	}
	warnRoot(d.svc.stderr, d.svc.uid) // after the no-config check: a root with no config sees the one line only (#678 P3-3)
	if f.tunnel == "" {
		return c.printOnly(env)
	}
	return c.tunnelFlow(l, env, scfg)
}

// connectorValues prints the values screen, then settles the token question.
func (c *connector) connectorValues(url string, env func(string) string) {
	c.say("Connector values (Claude Chat, custom connector):")
	c.say("  URL:     %s", url)
	mode := authModeOf(env)
	if mode == security.ModeOAuth { // ADR-039 S5: no static token, so no header and no token to show
		c.say("  Auth:    %s", oauthConnectorAuth)
		return
	}
	c.say("  Header:  Authorization: Bearer <%s>", tokenReference(env))
	c.tokenSection(env)
	if mode == security.ModeBoth {
		c.say("  Or OAuth, \"Your own OAuth client\": the client id and secret that `cirak oauth client` printed")
	}
}

// oauthConnectorAuth is the values screen's line for auth.mode=oauth: where the connector's credentials come from.
const oauthConnectorAuth = "OAuth, \"Your own OAuth client\": the client id and secret that `cirak oauth client` printed; there is no header and no token"

func tokenReference(env func(string) string) string {
	switch {
	case env("CIRAK_TOKEN_FILE") != "":
		return "the contents of " + env("CIRAK_TOKEN_FILE")
	case env("CIRAK_TOKEN_CREDENTIAL") != "":
		return "the systemd credential " + strconv.Quote(env("CIRAK_TOKEN_CREDENTIAL"))
	}
	return "the token (no token file is configured)"
}

// tokenSection decides, once, whether the token is shown: only with --show-token on a terminal, or yes at the
// prompt on a terminal. --yes never prints.
func (c *connector) tokenSection(env func(string) string) {
	show := c.f.showToken && c.d.outTTY
	if !show && c.d.inTTY && c.d.outTTY && !c.f.yes && env("CIRAK_TOKEN_FILE") != "" {
		show = yes(c.ask("Show the token now so you can paste it into Claude? [y/N] "))
	}
	if show {
		c.showToken(env)
		return
	}
	c.say("  Token:   not shown (--show-token prints it on a terminal)")
}

// showToken is the only place that writes the token, and it writes it once per run.
func (c *connector) showToken(env func(string) string) {
	if c.shown {
		return
	}
	path := env("CIRAK_TOKEN_FILE")
	tok, err := readSecret(func(k string) string {
		if k == "CIRAK_TOKEN_FILE" {
			return path
		}
		return ""
	}, "CIRAK_TOKEN")
	if err != nil || tok == "" {
		c.say("  Token:   not shown (the token file could not be read)")
		return
	}
	c.shown = true
	c.say("  Token (shown once; run `set +o history` first so your shell does not record it, and clear the screen afterwards):")
	c.say("%s", tok)
}

func (c *connector) printOnly(env func(string) string) int {
	origin := env("CIRAK_PUBLIC_ORIGIN")
	if origin == "" {
		c.say("Claude Chat cannot reach 127.0.0.1: this Bridge is not in remote mode, so Anthropic's cloud has no address to call.")
		c.say("To reach it you need a public HTTPS address in front of the Bridge, either:")
		c.say("  cirak connect --tunnel cloudflared   an EXPERIMENTAL Cloudflare quick tunnel (a third party terminates TLS; see ADR-029)")
		c.say("  your own public host and certificate, see docs/deploy/PRIVATE_HTTPS_PREPARATION.md")
		return 0
	}
	c.connectorValues(strings.TrimSuffix(origin, "/")+"/mcp", env)
	return 0
}

const consentText = `Quick tunnel (experimental)

cirak will start cloudflared, which gives this Bridge a public https://<random>.trycloudflare.com address.

  - Cloudflare terminates TLS at that address: a third party can see every request and response, including
    prompts, file contents and session history.
  - The address changes every time the tunnel starts, so after every restart of the tunnel you must remove the
    connector in Claude and add it again.
  - There is no uptime guarantee; Cloudflare offers quick tunnels for development and testing.
  - Your bearer token is the only protection: the public address answers 401 to anyone without it.

If you continue, cirak will then set the remote-mode settings in your config (a backup is kept) and restart the
Bridge after checking that no execution is in flight.
Nothing has been started yet.
`

func (c *connector) tunnelFlow(l *loaded, env func(string) string, scfg serviceConfig) int {
	ctx := c.d.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	path := l.path
	if path == "" {
		return c.fail("connect --tunnel writes the remote settings to the config file and none was found; run cirak init first")
	}
	pre, code := c.preconditions(path, env)
	if code != 0 {
		return code
	}
	// Consent, in the command's own words, before any process starts or any file is written.
	fmt.Fprint(c.d.svc.stdout, consentText)
	switch {
	case c.f.yes:
		c.say("--yes: consent given.")
	case !c.d.inTTY:
		return c.fail("consent needs a terminal or --yes; nothing was started")
	default:
		if !yes(c.ask("Continue with a Cloudflare quick tunnel? [y/N] ")) {
			c.say("Declined: nothing was started and nothing was written.")
			return 1
		}
	}
	svc := &service{d: c.d.svc, cfg: scfg}
	running, err := svc.bridgeRunning(ctx)
	if err != nil {
		return c.fail("%v", err)
	}
	if running {
		if err := svc.guard(ctx, c.f.force); err != nil {
			return c.fail("%v; nothing was started", err)
		}
	}
	certPath, keyPath, err := ensureOriginCert(filepath.Join(filepath.Dir(path), "origin"), c.d.now(), c.d.random)
	if err != nil {
		return c.fail("%v", err)
	}
	proc, err := c.d.start(ctx, pre.bin, tunnelArgs(pre.dialHost, pre.port, certPath), tunnelEnv(c.d.environ))
	if err != nil {
		return c.fail("cannot start %s: %v", cloudflaredName, err)
	}
	w := watchTunnel(proc.Output())
	host, err := waitForHost(ctx, w, c.d.hostTimeout)
	if err != nil {
		proc.Stop()
		return c.fail("%v; the tunnel was stopped and nothing was written", err)
	}
	origin := "https://" + host
	if _, err := security.NewRemoteWithMaxLifetime(origin, pre.principal, pre.expires, pre.maxLife); err != nil {
		proc.Stop()
		return c.fail("the remote settings are not valid: %v; the tunnel was stopped and nothing was written", err)
	}
	if code := c.writeRemoteConfig(path, pre, origin, certPath, keyPath); code != 0 {
		proc.Stop()
		return code
	}
	if code := c.restartBridge(ctx, svc, running, path, pre); code != 0 {
		proc.Stop()
		return code
	}
	if authModeOf(env) == security.ModeBoth {
		c.say("auth.mode=both: an OAuth grant is bound to the connector's address, so every OAuth grant made for this address is refused after the tunnel restarts; the static token keeps working.")
	}
	c.connectorValues(origin+"/mcp", env)
	c.say("Quick tunnel (experimental): the address changes every time the tunnel starts.")
	c.say("Keep this command running: when it ends the address stops working, and the connector must be removed and added again.")
	return c.supervise(ctx, proc, w, host)
}

type tunnelPre struct {
	bin, dialHost, port, principal string
	expires                        time.Time
	maxLife                        time.Duration
	oldRaw                         []byte
}

// preconditions checks everything that does not need a process or a write, so a setup that cannot work is
// refused before the consent question is asked.
func (c *connector) preconditions(path string, env func(string) string) (tunnelPre, int) {
	var p tunnelPre
	fail := func(format string, a ...any) (tunnelPre, int) { return p, c.fail(format, a...) }
	if authModeOf(env) == security.ModeOAuth { // ADR-039 S5: every grant is bound to the address it was made for, and a quick tunnel has a new one at every start
		return fail("connect --tunnel is refused in auth.mode=oauth: the quick-tunnel address changes every time the tunnel starts, and every OAuth grant is bound to the address it was made for. Use your own public host (docs/deploy/PRIVATE_HTTPS_PREPARATION.md)")
	}
	originDir := filepath.Join(filepath.Dir(path), "origin")
	ownCert, ownKey := filepath.Join(originDir, "origin.crt"), filepath.Join(originDir, "origin.key")
	cert, key, origin := env("CIRAK_TLS_CERT"), env("CIRAK_TLS_KEY"), env("CIRAK_PUBLIC_ORIGIN")
	if cert != "" || key != "" {
		if cert != ownCert || key != ownKey {
			return fail("the config already names its own TLS certificate; connect --tunnel would replace it. Use your own public host (docs/deploy/PRIVATE_HTTPS_PREPARATION.md) or remove server.tls first")
		}
	}
	if origin != "" && !quickTunnelHostPattern.MatchString(origin) {
		return fail("the config already names a public origin that is not a quick-tunnel address; connect --tunnel would replace it. Remove server.public_origin first or keep your own host")
	}
	maxLife, err := security.ParseTokenMaxLifetime(env("CIRAK_TOKEN_MAX_LIFETIME"))
	if err != nil {
		return fail("%v", err)
	}
	if maxLife > connectTokenMaxLife {
		maxLife = connectTokenMaxLife
	}
	p.maxLife = maxLife
	exp := env("CIRAK_TOKEN_EXPIRES")
	if exp == "" {
		return fail("token.expires is not set: set a deadline within %s in the config (a tunnel is remote mode, which needs one)", maxLife)
	}
	p.expires, err = time.Parse(time.RFC3339, exp)
	if err != nil {
		return fail("token.expires must be RFC 3339")
	}
	now := c.d.now()
	if !p.expires.After(now) {
		return fail("token.expires has passed: rotate the token and set a new deadline within %s", maxLife)
	}
	if p.expires.After(now.Add(maxLife)) {
		return fail("token.expires is more than %s away: a tunnel's token lives at most %s; set an earlier deadline", maxLife, maxLife)
	}
	tokenFile := env("CIRAK_TOKEN_FILE")
	if tokenFile == "" {
		return fail("connect --tunnel needs token.file (a systemd credential cannot be checked from here)")
	}
	tok, err := readSecret(func(k string) string {
		if k == "CIRAK_TOKEN_FILE" {
			return tokenFile
		}
		return ""
	}, "CIRAK_TOKEN")
	if err != nil {
		return fail("the token file is not usable: %v", err)
	}
	if min := security.TokenMinLength(maxLife); len(tok) < min {
		return fail("the token is shorter than %d characters, which a %s token needs", min, maxLife)
	}
	p.principal = env("CIRAK_PRINCIPAL")
	if p.principal == "" {
		p.principal = defaultPrincipal
	}
	if _, err := security.NewRemoteWithMaxLifetime("https://placeholder.trycloudflare.com", p.principal, p.expires, maxLife); err != nil {
		return fail("remote mode: %v", err)
	}
	listen := env("CIRAK_LISTEN")
	if listen == "" {
		listen = "127.0.0.1:8080"
	}
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return fail("server.listen %q is not host:port", listen)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return fail("server.listen port %q is not valid", port)
	}
	// The daemon's own rule for a remote listener first, then the tunnel's: it dials the Bridge on loopback.
	if err := security.ValidateListen(listen, true); err != nil {
		return fail("server.listen %q: %v", listen, err)
	}
	switch host {
	case "127.0.0.1", "localhost":
		p.dialHost = "127.0.0.1"
	case "::1":
		p.dialHost = "::1"
	default:
		return fail("server.listen is %q: the tunnel connects to the Bridge on loopback, so it must listen on 127.0.0.1 or ::1", listen)
	}
	p.port = port
	p.bin, err = c.d.lookPath(cloudflaredName)
	if err != nil {
		return fail("%s was not found in PATH: install it (https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/) and run this again", cloudflaredName)
	}
	p.oldRaw, err = config.ReadChecked(path, c.d.fileUID)
	if err != nil {
		return fail("%v", err)
	}
	return p, 0
}

func (c *connector) writeRemoteConfig(path string, pre tunnelPre, origin, certPath, keyPath string) int {
	dec := json.NewDecoder(bytes.NewReader(pre.oldRaw))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return c.fail("the config is not JSON: %v", err)
	}
	server, _ := m["server"].(map[string]any)
	if server == nil {
		server = map[string]any{}
	}
	server["public_origin"] = origin
	server["principal"] = pre.principal
	server["tls"] = map[string]any{"cert_file": certPath, "key_file": keyPath}
	m["server"] = server
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return c.fail("%v", err)
	}
	data = append(data, '\n')
	if _, err := config.Parse(data); err != nil {
		return c.fail("internal: the new config does not pass the strict parser: %v", err)
	}
	backup, err := backupAndReplace(path, data, 0o600, stamp(c.d.now()), c.d.random)
	if err != nil {
		return c.fail("%v", err)
	}
	c.say("wrote %s (mode 0600); backup: %s", path, backup)
	out, code := c.runCheck(path)
	if code >= 2 {
		c.say("%s", strings.TrimRight(out, "\n"))
		_ = atomicReplace(path, pre.oldRaw, 0o600, c.d.random)
		return c.fail("config check refused the new config; the old config was restored (the backup %s stays)", backup)
	}
	return 0
}

func (c *connector) runCheck(path string) (string, int) {
	if c.d.check != nil {
		return c.d.check(path)
	}
	var buf bytes.Buffer
	code := runConfig([]string{"check", "--config", path}, c.d.svc.getenv, c.d.environ, int(c.d.fileUID), &buf, &buf)
	return buf.String(), code
}

// restartBridge applies the new config. The restart guard has already been satisfied (or overridden with
// --force); a Bridge that cannot be stopped leaves the old config in place.
func (c *connector) restartBridge(ctx context.Context, svc *service, running bool, path string, pre tunnelPre) int {
	restore := func() { _ = atomicReplace(path, pre.oldRaw, 0o600, c.d.random) }
	if running {
		if err := svc.stop(ctx, c.f.force); err != nil {
			restore()
			return c.fail("%v; the old config was restored", err)
		}
	}
	if svc.kind(ctx) == serviceForeground {
		c.say("No user service manager: start (or restart) the Bridge yourself with `cirak start`; it reads the new config.")
		return 0
	}
	if err := svc.start(ctx); err != nil {
		return c.fail("the config was written but the Bridge did not start: %v", err)
	}
	return 0
}

func (s *service) bridgeRunning(ctx context.Context) (bool, error) {
	k := s.kind(ctx)
	if _, notOurs := s.notOurs(k); notOurs {
		return false, nil // a service cirak did not write is not the Bridge this command restarts
	}
	switch {
	case isSystemd(k):
		return s.systemdActive(ctx, k)
	case isLaunchd(k):
		_, err := s.d.runner.Output(ctx, "launchctl", "print", s.launchTarget(k))
		return err == nil, nil
	}
	return false, nil
}

const reEntry = "remove the connector in Claude, run `cirak connect --tunnel cloudflared` again, then add the connector again with the new address"

// supervise keeps the tunnel alive until it ends, the address changes or the operator interrupts. It never
// restarts the tunnel: a restart changes the address, so it is the operator's decision.
func (c *connector) supervise(ctx context.Context, proc tunnelProc, w *tunnelWatcher, host string) int {
	waited := make(chan error, 1)
	go func() { waited <- proc.Wait() }()
	lines, eof := w.lines, w.eof
	for {
		select {
		case <-ctx.Done():
			proc.Stop()
			c.say("Tunnel stopped: the address is gone. The next start gets a new address; %s.", reEntry)
			return 0
		case err := <-waited:
			msg := "tunnel ended"
			if err != nil {
				msg += " (" + err.Error() + ")"
			}
			fmt.Fprintf(c.d.svc.stderr, "connect: %s: the address https://%s no longer works. %s.\n", msg, host, reEntry)
			return 1
		case line := <-lines:
			for _, h := range tunnelHostsIn(line) {
				if h != host {
					proc.Stop()
					fmt.Fprintf(c.d.svc.stderr, "connect: the tunnel address changed: the config still names https://%s, which no longer works. The tunnel was stopped; %s.\n", host, reEntry)
					return 1
				}
			}
		case <-eof:
			eof = nil // the stream ended; the process exit is reported through Wait
		}
	}
}

// productionConnectDeps wires the process. Tests replace every field.
func productionConnectDeps(getenv func(string) string, environ []string, ctx context.Context) connectDeps {
	svc := productionServiceDeps(getenv)
	return connectDeps{
		svc: svc, fileUID: uint32(svc.uid), environ: environ, now: time.Now, random: rand.Reader,
		inTTY: stdinIsTerminalPortable() && isTerminal(0), outTTY: isTerminal(1),
		lookPath: lookPathProduction, start: execTunnelStarter, hostTimeout: 90 * time.Second, ctx: ctx,
	}
}
