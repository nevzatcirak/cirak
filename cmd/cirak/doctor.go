package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/admin"
	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/mcpclient"
	"github.com/nevzatcirak/cirak/internal/ocdata"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/security"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// `cirak doctor` (ADR-027 section 3): read-only diagnostics, safe to paste. It runs everything `config check`
// runs on the same effective configuration, then adds the live and the host checks: the OpenCode reads, the
// sockets, the lifecycle and overlay directories, the ACL and the Claude files, the environment, and with --smoke
// one bounded MCP handshake against an already-running service. It never starts a listener, never writes, never
// restarts anything, and never includes a token, a password or a free-text provider error.

const doctorUsage = `usage: cirak doctor [--config path] [--listen addr] [--read-only] [--token-file path]
                    [--from-unit name | --env-file path] [--smoke] [--fix [--yes | --dry-run]] [--no-ack]

Read-only diagnostics of the configuration a start would use, with no listener and no write. Exit 0 all checks
pass, 1 warnings or unverified items, 2 a check failed. --from-unit reads the environment of a systemd unit
(systemctl show, then its EnvironmentFile= files; run as root or as a user that can read them) instead of your
shell; --env-file reads one environment file the same way. --smoke makes one bounded initialize + tools/list call
against the ALREADY RUNNING local service: no prompt, no mutation. --fix is the one mutation: for each offending
directory of a private path that you own it asks chmod go-w <path>? [y/N] (--yes applies all, --dry-run changes
nothing), removes only group/other write, never follows a symlink, never touches another owner's directory, and
re-checks; the same prompt, --yes and --dry-run apply to the OpenCode data directory and its database files when others can
read them (chmod go-rwx, only what you own). --no-ack prints acknowledged warnings (doctor.acknowledge) raw.
`

// doctorDeps is every side effect of the doctor, injected: tests use temp files, loopback servers and fakes.
type doctorDeps struct {
	getenv         func(string) string
	environ        []string
	uid            int
	now            func() time.Time
	stdout, stderr io.Writer
	showUnit       func(ctx context.Context, name string) (string, error)
	readFile       fileReader
	openCode       func(ctx context.Context, baseURL, username, password string) openCodeLive
	dial           func(network, addr string, timeout time.Duration) error
	smoke          func(ctx context.Context, endpoint, token string) ([]string, error)
	stageDir       func() (string, error)                                                     // a private directory for a file `config import` may not write itself
	random         io.Reader                                                                  // the names of temporary files and nothing else
	lookupUser     func(name string) (uid, gid uint32, err error)                             // the account database, for the unit's User=
	lookupGroup    func(name string) (gid uint32, err error)                                  // and its Group=
	procListen     func(pid, port int) (bool, error)                                          // whether MainPID listens on a port in its own namespace
	unit           *unitContext                                                               // set for --from-unit: the identity every check is made as
	claudeRun      claudeRunner                                                               // ADR-021 A1 S1: the fixed-argv probe of the pinned claude (nil: not probed)
	userName       string                                                                     // the invoking user's account name ("" when unknown)
	stdin          io.Reader                                                                  // the answers of the --fix prompts (ADR-032 S1)
	noAck          bool                                                                       // --no-ack: print acknowledged warnings raw (ADR-032 S1)
	adminReport    func(ctx context.Context, socket string) (admin.Report, error)             // ADR-032 S2: hello + status of the running process (nil: not asked)
	ocData         ocdata.FS                                                                  // task #1090: the file system of the OpenCode data check (nil: the check is off)
	ocHome         func() (string, error)                                                     // the service user's home for that check (nil: the source's home)
	gitConfigGet   func(file, key string) string                                              // #1100: the worker identity reader, user.name/user.email only (nil: git)
	procNet        func(name string) ([]byte, error)                                          // ADR-038 Q6 (c): /proc/net/tcp and tcp6, read-only (nil: the OpenCode user check is off)
	sysctl         func(name string) (string, error)                                          // task #1310: one /proc/sys setting by dotted name, read-only (nil: the AppArmor check is off)
	consoleLine    func(ctx context.Context) (line string, down bool)                         // CONSOLE-STAYS (#3126): whether the console unit runs (nil: no line)
	stopReason     func(ctx context.Context) stopReport                                       // task #1491: why the user service is stopped, read-only (nil: no line)
	daemonRange    func(ctx context.Context, socket string, uid int) (docker.APIRange, error) // task #1755: the Docker daemon's API range for `config check --daemon-socket` (nil: the real probe)
	claudeManaged  *managedSettingsFS                                                         // task #1294: Claude Code's managed settings, read-only (nil: the check is off)
}

// openCodeLive is the result of the live OpenCode reads: Status is the HTTP status of the first failing read
// (0 for a transport failure), OK is true when both reads answered.
type openCodeLive struct {
	OK     bool
	Status int
}

type doctorOptions struct {
	serve    serveFlags
	fromUnit string
	envFile  string
	smoke    bool
	// ADR-032 S1: --fix offers chmod go-w for every offending private-path component the caller owns; --yes applies all, --dry-run
	// lists and changes nothing; --no-ack prints acknowledged warnings raw.
	fix, yes, dryRun, noAck bool
}

var unitNamePattern = regexp.MustCompile(`^[A-Za-z0-9:_.@-]{1,200}$`)

func runDoctor(args []string, d doctorDeps) int {
	fs, sf := newFlagSet("cirak doctor", io.Discard)
	opts := doctorOptions{}
	fs.StringVar(&opts.fromUnit, "from-unit", "", "read the environment of this systemd unit instead of the shell")
	fs.StringVar(&opts.envFile, "env-file", "", "read this environment file instead of the shell")
	fs.BoolVar(&opts.smoke, "smoke", false, "one initialize + tools/list call against the running local service")
	fs.BoolVar(&opts.fix, "fix", false, "offer chmod go-w for each offending private-path component you own, and chmod go-rwx for the OpenCode data directory and database files you own, and chmod 0700 for a worker directory of yours that is only too open (y/N); never sudo, never a printed command")
	fs.BoolVar(&opts.yes, "yes", false, "with --fix: apply every offered fix without a prompt")
	fs.BoolVar(&opts.dryRun, "dry-run", false, "with --fix: list the fixes and change nothing")
	fs.BoolVar(&opts.noAck, "no-ack", false, "print acknowledged warnings (doctor.acknowledge) raw, with the acknowledgement state")
	fs.Usage = func() { fmt.Fprint(d.stderr, doctorUsage) }
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		fmt.Fprint(d.stderr, doctorUsage)
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if opts.fromUnit != "" && opts.envFile != "" {
		fmt.Fprintln(d.stderr, "doctor: --from-unit and --env-file are exclusive")
		return 2
	}
	if (opts.yes || opts.dryRun) && !opts.fix {
		fmt.Fprintln(d.stderr, "doctor: --yes and --dry-run need --fix")
		return 2
	}
	if opts.yes && opts.dryRun {
		fmt.Fprintln(d.stderr, "doctor: --yes and --dry-run are exclusive")
		return 2
	}
	d.noAck = opts.noAck
	opts.serve = *sf
	if opts.fromUnit == "" && opts.envFile == "" && sf.config == "" {
		// rc.2 "noise": with no config file and no explicit environment there is nothing to diagnose
		if path, _, _, err := locateConfigFull("", d.getenv, processHome); err == nil && noConfig(path, "", envExplicit(d.getenv)) {
			fmt.Fprintln(d.stderr, noConfigLine)
			return 1
		}
	}
	rep := &report{out: d.stdout}
	doctor(rep, opts, d)
	fixed := 0
	if opts.fix {
		// ONE reader over stdin serves every prompt of the run: two readers on the same pipe let the first buffer the answers of the second.
		in := d.stdin
		if in == nil {
			in = os.Stdin
		}
		answers := bufio.NewReader(in)
		if len(rep.chain) > 0 || len(rep.data) == 0 {
			fixed += fixChain(rep.chain, opts, d, answers)
		}
		fixed += fixOpenCodeData(rep.data, opts, d, answers)
		fixed += fixWorkerDirs(rep.modeDirs, opts, d, answers)
	}
	if fixed > 0 {
		fmt.Fprintln(d.stdout, "re-check after the fix:")
		rep = &report{out: d.stdout}
		doctor(rep, opts, d)
	}
	switch rep.code() {
	case 0:
		fmt.Fprintln(d.stdout, "result: all checks pass")
	case 1:
		fmt.Fprintln(d.stdout, "result: warnings (exit 1)")
	default:
		fmt.Fprintln(d.stdout, "result: a check failed (exit 2)")
	}
	return rep.code()
}

// fixChain is `doctor --fix` (ADR-032 S1): it offers chmod go-w for every fixable component of the collected private path chains,
// once per path, in the order found (root first), and returns how many it changed. A component that is not the caller's is named
// and never modified; a symlink or a non-directory is never fixed. The change is security.FixGoW: O_NOFOLLOW|O_DIRECTORY plus
// fchmod on that descriptor.
func fixChain(issues []security.ChainIssue, o doctorOptions, d doctorDeps, answers *bufio.Reader) int {
	seen := map[string]bool{}
	fixed, offered := 0, 0
	for _, i := range issues {
		if seen[i.Path] {
			continue
		}
		seen[i.Path] = true
		if !i.Fixable {
			if i.Kind == security.ChainWritable || i.Kind == security.ChainNotOwned {
				fmt.Fprintf(d.stdout, "not yours; ask its owner: %s (%s)\n", i.Path, i.String())
			} else {
				fmt.Fprintf(d.stdout, "not fixed by --fix: %s\n", i.String())
			}
			continue
		}
		offered++
		switch {
		case o.dryRun:
			fmt.Fprintf(d.stdout, "would chmod go-w %s (mode %04o)\n", i.Path, i.Mode.Perm())
			continue
		case !o.yes:
			fmt.Fprintf(d.stdout, "chmod go-w %s? [y/N] ", i.Path)
			line, _ := answers.ReadString('\n')
			fmt.Fprintln(d.stdout)
			if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
				fmt.Fprintf(d.stdout, "skipped: %s (still offending)\n", i.Path)
				continue
			}
		}
		before, after, err := security.FixGoW(i.Path, d.uid)
		if err != nil {
			fmt.Fprintf(d.stdout, "not fixed: %v\n", err)
			continue
		}
		fixed++
		fmt.Fprintf(d.stdout, "fixed: %s %04o -> %04o\n", i.Path, before.Perm(), after.Perm())
	}
	if offered == 0 {
		fmt.Fprintln(d.stdout, "fix: no offending private-path component of yours to fix")
	}
	return fixed
}

func doctor(rep *report, o doctorOptions, d doctorDeps) {
	src, ok := d.selectSource(rep, o.fromUnit, o.envFile)
	if !ok {
		return
	}
	getenv, environ := src.getenv, src.environ
	d.unit = src.unit // every check below is made as the unit's service user and through its credentials
	rep.ok("%s", doctorIdentity(d, o))
	if o.fromUnit == "" {
		rep.svcUser = d.userName
	}
	if src.unit != nil {
		if src.unit.err != nil {
			rep.refuse("unit %s: %v", o.fromUnit, src.unit.err)
			return
		}
		fmt.Fprintln(rep.out, src.unit.describe())
	}
	if src.fromSrc {
		compareWithConfig(rep, o.serve, src, d)
	}
	env, ld := checkConfigurationHome(rep, o.serve, getenv, environ, d.serviceUID(), true, src.home, src.fromSrc, d.unit)
	if ld == nil {
		return
	}
	now := d.now()
	checkTokenDeadline(rep, env, now)
	checkTunnelOrigin(rep, env)
	checkTLS(rep, env, now, d)
	cfg, _ := readIngressAt(env, now)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	checkOpenCodeLive(rep, ld, env, d, ctx)
	checkOpenCodeUser(rep, env, d)
	checkSockets(rep, env, cfg, d)
	if o.fromUnit == "" && o.envFile == "" {
		doctorStopReason(rep, d.stopReason) // task #1491: a stopped Bridge says why, from the user manager's own record
	}
	if o.fromUnit == "" && o.envFile == "" && d.consoleLine != nil {
		if line, down := d.consoleLine(ctx); line != "" {
			if down {
				rep.warn("%s", line)
			} else {
				rep.ok("%s", line)
			}
		}
	}
	checkLifecycleHost(rep, env, d.serviceUID(), d.unit)
	checkACLHost(rep, env)
	checkClaudeSingleUserHost(rep, env, d)
	checkPublishHost(rep, env)
	checkClaudeWorkerPrereqHost(rep, env, getenv, d, aclRootsQuiet(env, d), src.home, ld.path)
	checkOpenCodeData(rep, getenv, src.home, d)
	checkEnvironmentNames(rep, environ, o.fromUnit != "" || o.envFile != "")
	if o.smoke {
		checkSmoke(rep, ld, env, cfg, d, ctx)
	}
}

func unitSourceLines(rep *report, what string, u *unitEnvironment) {
	fmt.Fprintf(rep.out, "environment source: %s (names and paths only; no value is shown)\n", what)
	for _, p := range u.FilesRead {
		fmt.Fprintf(rep.out, "  read: %s\n", p)
	}
	for _, p := range u.Skipped {
		fmt.Fprintf(rep.out, "  skipped (optional, missing): %s\n", p)
	}
	rep.ok("environment source parsed")
}

// serviceUID is the uid the ownership rules compare against: the unit's account for --from-unit, else the doctor's own.
func (d doctorDeps) serviceUID() int {
	if d.unit != nil {
		return int(d.unit.uid)
	}
	return d.uid
}

func (d doctorDeps) unitSource(name string) (*unitEnvironment, error) {
	if !unitNamePattern.MatchString(name) {
		return nil, errors.New("not a valid unit name")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	text, err := d.showUnit(ctx, name)
	if err != nil {
		return nil, errors.New("systemctl show failed (is the unit name right, and is systemd available?)")
	}
	assign, files, unset, svc, err := parseSystemctlShow(text)
	if err != nil {
		return nil, err
	}
	u, err := loadUnitEnvironment(assign, files, unset, d.readFile)
	if err != nil {
		return nil, err
	}
	if svc == nil {
		svc = &unitService{}
	}
	u.Service = svc
	return u, nil
}

// tokenWarnWithin is how long before the deadline doctor starts to warn (5 days; it was 48 hours, task #1203: a deadline up to 720h away needs time to rotate in).
const tokenWarnWithin = 5 * 24 * time.Hour

// checkTokenDeadline reports the recorded rotation deadline of a local token (no runtime expiry, ADR-019).
func checkTokenDeadline(rep *report, env func(string) string, now time.Time) {
	mode := authModeOf(env)
	if mode == security.ModeOAuth { // ADR-039 S5: no static token, so no deadline to keep (a leftover one is named by the oauth check)
		rep.ok("token deadline: not used (auth.mode=oauth has no static token)")
		return
	}
	only := ""
	if mode == security.ModeBoth { // a rotation stops only the static token (ADR-039 section 5.1)
		only = " (the static token only; OAuth grants are not affected)"
	}
	v := env("CIRAK_TOKEN_EXPIRES")
	if v == "" {
		rep.ok("token deadline: none recorded")
		return
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return // the ingress check above already refused it
	}
	left := t.Sub(now)
	switch {
	case left <= 0:
		rep.warn("token deadline passed on %s: run `cirak token rotate` (local mode enforces no expiry, ADR-019)%s", t.UTC().Format("2006-01-02"), only)
		rep.block(fixTokenRotate())
	case left < tokenWarnWithin:
		rep.warn("token deadline in %d hour(s), on %s: run `cirak token rotate` soon%s", int(left.Hours()), t.UTC().Format("2006-01-02"), only)
		rep.block(fixTokenRotate())
	default:
		rep.ok("token deadline in %d day(s), on %s", int(left.Hours()/24), t.UTC().Format("2006-01-02"))
	}
}

// checkTunnelOrigin is the ADR-029 S5 hint for a connector URL that is a Cloudflare quick tunnel: that address
// changes every time the tunnel restarts, so a restart means a new URL and the connector has to be added again. It
// is a hint, never a warning (the exit code does not change), and it names only the host, which is public. In auth.mode both and oauth it is also one warning (ADR-039 S5): a grant is bound to the address.
func checkTunnelOrigin(rep *report, env func(string) string) {
	// The same strict parser `cirak connect` uses (one host label, https, no port, path or userinfo, not the
	// cloudflared API endpoint), so the hint is shown for exactly the addresses connect would have written.
	host, ok := parseQuickTunnelHost(env("CIRAK_PUBLIC_ORIGIN"))
	if !ok {
		return
	}
	rep.ok("hint: server.public_origin is a Cloudflare quick-tunnel address (%s): it changes every time the tunnel restarts; after a restart run `cirak connect` and add the connector in claude.ai again (ADR-029 C)", host)
	if mode := authModeOf(env); mode != security.ModeBearer { // ADR-039 S5: a grant is bound to the address it was made for
		rep.warn("auth.mode=%s with a quick-tunnel address: every OAuth grant is bound to the connector's address (origin + /mcp), so each one is refused after the tunnel restarts and the connector must be paired again; use your own host (docs/deploy/PRIVATE_HTTPS_PREPARATION.md)", mode)
	}
}

// checkTLS reports a TLS pair: the certificate's expiry and the key's presence and mode. Neither content is
// printed, and the key is never read.
func checkTLS(rep *report, env func(string) string, now time.Time, d doctorDeps) {
	cert, key := env("CIRAK_TLS_CERT"), env("CIRAK_TLS_KEY")
	if cert == "" && key == "" {
		return
	}
	if cert == "" || key == "" {
		rep.refuse("tls: a certificate and a key are both required")
		return
	}
	// A path inside the unit's credentials directory is read from the file LoadCredential= copies it from.
	certNote, keyNote := "", ""
	keySource, keyManaged := key, false
	if u := d.unit; u != nil {
		if _, _, kind := u.credentialSource(cert); kind == credInvalid {
			rep.refuse("tls.cert_file is inside the unit's credentials directory but is not a clean credential name")
			return
		}
		if _, _, kind := u.credentialSource(key); kind == credInvalid {
			rep.refuse("tls.key_file is inside the unit's credentials directory but is not a clean credential name")
			return
		}
		if name, src, kind := u.credentialSource(cert); kind == credFile {
			cert, certNote = src, fmt.Sprintf(" (via LoadCredential %q)", name)
		} else if kind == credManaged {
			rep.unverified("tls.cert_file: credential %q is supplied by systemd itself: not checked here", name)
			cert = ""
		} else if kind == credUnknown {
			rep.refuse("tls.cert_file names credential %q, which no LoadCredential=, LoadCredentialEncrypted= or SetCredential= of the unit declares", name)
			return
		}
		if name, src, kind := u.credentialSource(key); kind == credFile {
			keySource, keyNote = src, fmt.Sprintf(" (via LoadCredential %q)", name)
		} else if kind == credManaged {
			keyManaged = true
			rep.unverified("tls.key_file: credential %q is supplied by systemd itself: not checked here", name)
		} else if kind == credUnknown {
			rep.refuse("tls.key_file names credential %q, which no LoadCredential=, LoadCredentialEncrypted= or SetCredential= of the unit declares", name)
			return
		}
	}
	if cert != "" {
		data, err := d.readFile(cert)
		if err != nil {
			rep.refuse("tls.cert_file is unreadable")
			return
		}
		notAfter, err := parseCertificateNotAfter(data)
		if err != nil {
			rep.refuse("tls.cert_file %v", err)
			return
		}
		switch left := notAfter.Sub(now); {
		case left <= 0:
			rep.refuse("tls certificate expired on %s", notAfter.UTC().Format("2006-01-02"))
		case left < 14*24*time.Hour:
			rep.warn("tls certificate expires in %d day(s), on %s%s", int(left.Hours()/24), notAfter.UTC().Format("2006-01-02"), certNote)
		default:
			rep.ok("tls certificate valid until %s%s", notAfter.UTC().Format("2006-01-02"), certNote)
		}
	}
	if keyManaged {
		return
	}
	info, err := os.Lstat(keySource)
	switch {
	case err != nil || !info.Mode().IsRegular():
		rep.refuse("tls.key_file must be a private regular file (mode 0600)")
	case keyNote != "":
		// a LoadCredential= source: root or the service user owns it, no access for others, no group write
		if p := d.unit.sourceProblem(info); p != "" {
			rep.refuse("tls.key_file: the LoadCredential= source %s", p)
		} else {
			rep.ok("tls key present and private%s", keyNote)
		}
	case info.Mode().Perm()&0o077 != 0:
		rep.refuse("tls.key_file must be a private regular file (mode 0600)")
	default:
		rep.ok("tls key present and private")
	}
}

// checkOpenCodeLive performs the reads the Bridge makes (GET /session/status and GET /session): reachability, and
// a 401 or 403 is a credential problem. The version is "unknown" (no supported endpoint, D30 Q7).
func checkOpenCodeLive(rep *report, ld *loaded, env func(string) string, d doctorDeps, ctx context.Context) {
	password := ""
	switch {
	case unresolved(ld, "harness.opencode.password_credential"):
		rep.unverified("opencode: the password is a systemd credential that is not visible here, so the live reads cannot be tried with it")
		return
	case env("OPENCODE_SERVER_PASSWORD") != "" || env("OPENCODE_SERVER_PASSWORD_FILE") != "":
		p, err := readSecretUnit(env, "OPENCODE_SERVER_PASSWORD", d.unit)
		switch {
		case errors.Is(err, errManagedCredential):
			rep.unverified("opencode: %v, so the live reads cannot be tried with it", err)
			return
		case err != nil:
			rep.refuse("opencode credentials: %v", err)
			return
		}
		password = p
	}
	base := env("OPENCODE_URL")
	if base == "" {
		base = defaultOpenCode
	}
	if _, err := opencode.New(base, env("OPENCODE_SERVER_USERNAME"), password); err != nil {
		return // already refused by the static check, which does not print the URL
	}
	res := d.openCode(ctx, base, env("OPENCODE_SERVER_USERNAME"), password)
	switch {
	case res.OK:
		rep.ok("opencode reachable at %s: status and session reads answered (version: unknown)", config.RedactURL(base))
	case res.Status == 401 || res.Status == 403:
		rep.refuse("opencode answered HTTP %d: a credential problem (check the username and the password file)", res.Status)
	case res.Status != 0:
		rep.warn("opencode answered HTTP %d to a read", res.Status)
	default:
		rep.warn("opencode is not reachable at %s (is it running? systemctl --user status opencode)", config.RedactURL(base))
	}
}

// checkSockets: the admin and dashboard socket directories and sockets, and the listener.
func checkSockets(rep *report, env func(string) string, cfg ingress, d doctorDeps) {
	for _, s := range []struct{ name, path string }{{"writer.admin_socket", env("CIRAK_ADMIN_SOCKET")}, {"dashboard.socket", env("CIRAK_DASHBOARD_SOCKET")}} {
		if s.path == "" {
			continue
		}
		dir := filepath.Dir(s.path)
		switch exists, err := privateDir(dir, d.serviceUID()); {
		case err != nil:
			rep.refuse("%s: %v", s.name, err)
			continue
		case !exists:
			rep.warn("%s: the directory %s does not exist yet (a service creates it, for example with RuntimeDirectory=)", s.name, dir)
			continue
		}
		info, err := os.Lstat(s.path)
		switch {
		case errors.Is(err, os.ErrNotExist):
			rep.ok("%s: directory private (drwx------), no socket yet (the service is not running)", s.name)
		case err != nil:
			rep.refuse("%s: %v", s.name, unwrapErr(err))
		case info.Mode()&os.ModeSocket == 0:
			rep.refuse("%s: %s exists and is not a socket", s.name, s.path)
		case info.Mode().Perm() != 0o600:
			rep.refuse("%s: the socket must be srw------- (mode 0600), not %o", s.name, info.Mode().Perm())
		default:
			if err := d.dial("unix", s.path, 2*time.Second); err != nil {
				rep.warn("%s: stale socket (nothing answers): remove %s only after the service is stopped", s.name, s.path)
			} else {
				rep.ok("%s: socket srw------- and answering", s.name)
			}
		}
	}
	if cfg.addr != "" {
		if cfg.remote == nil {
			rep.ok("listener %s is loopback (local mode)", cfg.addr)
		} else if cfg.cert != "" && cfg.key != "" {
			rep.ok("remote mode: TLS pair, public origin and principal are consistent")
		}
		var rpt *admin.Report
		if socket := env("CIRAK_ADMIN_SOCKET"); socket != "" && d.adminReport != nil && !cfg.readOnly {
			c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			if r, err := d.adminReport(c, socket); err == nil {
				rpt = &r
			}
			cancel()
		}
		reportListenerWithProcess(rep, cfg.addr, cfg.remote != nil, rpt, d)
		if rpt != nil {
			reportHeldGuards(rep, rpt.Status, env("CIRAK_ADMIN_SOCKET"))
		}
	}
}

// checkLifecycleHost: the host rules of each lifecycle root and the overlay directory (F-H5-1..3).
func checkLifecycleHost(rep *report, env func(string) string, uid int, unit *unitContext) {
	cfg, dir, err := lifecycleConfig(env, uid)
	if err != nil || cfg == nil {
		return // refused or off: already reported by the static check
	}
	for _, r := range cfg.Roots {
		info, err := os.Lstat(r.Path)
		if err != nil {
			rep.refuse("lifecycle root %s: %v", r.Path, unwrapErr(err))
			continue
		}
		owner, ok := fileOwnerFn(info)
		access, leaf := accessAs(unit, r.Path, false, canReadExec)
		switch {
		case !ok || (owner != 0 && int(owner) != uid):
			rep.refuse("lifecycle root %s must be owned by root or the service user", r.Path)
		case !access:
			rep.refuse("lifecycle root %s is not readable and traversable by the service user", r.Path)
		default:
			rep.ok("lifecycle root %s: owner and r-x as the service user%s", r.Path, leafNote(leaf))
		}
		if g, err := os.Lstat(filepath.Join(r.Path, ".git")); err == nil {
			if f, err := os.Open(filepath.Join(r.Path, ".git")); err != nil {
				rep.refuse("lifecycle root %s: its .git is not readable by the service user", r.Path)
			} else {
				f.Close()
				_ = g
			}
		}
	}
	if dir != "" {
		switch exists, err := privateDir(dir, uid); {
		case err != nil:
			rep.refuse("overlay.dir: %v", err)
		case !exists:
			rep.warn("overlay.dir %s does not exist yet (StateDirectory= creates it for a service)", dir)
		case !writable(unit, dir):
			rep.refuse("overlay.dir %s is not writable by the service user", dir)
		default:
			rep.ok("overlay.dir is private and writable")
		}
	}
}

// checkACLHost: the shape and the overlap of the allowlist, and the Claude files (stat only: the wrapper is never read).
func checkACLHost(rep *report, env func(string) string) {
	roots := splitList(env("CIRAK_ALLOWED_ROOTS"), string(os.PathListSeparator))
	sessions := splitList(env("CIRAK_ALLOWED_SESSIONS"), ",")
	seen := map[string]bool{}
	dup := 0
	for _, s := range sessions {
		if seen[s] {
			dup++
		}
		seen[s] = true
	}
	if dup > 0 {
		rep.warn("acl.sessions lists %d session ID(s) more than once", dup)
	}
	sorted := append([]string(nil), roots...)
	sort.Strings(sorted)
	overlaps := 0
	for i := range sorted {
		for j := i + 1; j < len(sorted); j++ {
			if sorted[j] == sorted[i] || strings.HasPrefix(sorted[j], strings.TrimSuffix(sorted[i], "/")+"/") {
				overlaps++
			}
		}
	}
	if overlaps > 0 {
		rep.warn("acl.roots has %d root(s) nested inside or equal to another (each session still needs its own entry)", overlaps)
	}
	if cmd := env("CIRAK_CLAUDE_COMMAND"); cmd != "" {
		info, err := os.Stat(cmd)
		switch {
		case err != nil:
			rep.refuse("harness.claude.command: %v", unwrapErr(err))
		case !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0:
			rep.refuse("harness.claude.command must be a regular executable file")
		case info.Mode().Perm()&0o022 != 0:
			rep.refuse("harness.claude.command must not be group or world writable")
		default:
			rep.ok("harness.claude.command: a regular executable file, not writable by others (its content is not read)")
		}
	}
}

// checkEnvironmentNames lists the names in effect, never a value.
func checkEnvironmentNames(rep *report, environ []string, fromSource bool) {
	var cirak, legacy, upstream []string
	for _, kv := range environ {
		name, v, _ := strings.Cut(kv, "=")
		if v == "" {
			continue
		}
		switch {
		case strings.HasPrefix(name, envPrefix):
			cirak = append(cirak, name)
		case strings.HasPrefix(name, legacyPrefix):
			legacy = append(legacy, name)
		case strings.HasPrefix(name, "OPENCODE_"):
			upstream = append(upstream, name)
		}
	}
	sort.Strings(cirak)
	sort.Strings(legacy)
	sort.Strings(upstream)
	src := "in this process"
	if fromSource {
		src = "in the source"
	}
	rep.ok("environment %s: %d CIRAK_ name(s) %v, %d legacy name(s) %v, OPENCODE_ names unchanged (not legacy) %v", src, len(cirak), cirak, len(legacy), legacy, upstream)
}

// doctorBaseTools are the 12 tools every daemon registers (the 11 of the original surface plus wait_execution, ADR-034 S1); the others of the 18 of the contract golden depend on the
// configuration.
var doctorBaseTools = []string{"find_sessions", "get_execution_result", "get_execution_status", "get_harness_capabilities", "get_repository", "get_session",
	"interrupt_execution", "list_repositories", "list_sessions", "read_session_history", "send_prompt", "wait_execution"}
var doctorArchiveTools = []string{"archive_session", "close_session", "unarchive_session"}

// expectedTools is the surface the configuration asks for: the 12 base tools, list_projects when the projects keys are set (ADR-033 S1), reply_permission unless the relay
// is off, list_catalog with a lifecycle config, create_session when it is not read-only; the archive trio is
// allowed (not required) with an overlay and no read-only, because a second writer without the lock lacks them.
func expectedTools(env func(string) string, uid int, readOnly bool) (required, allowed map[string]bool) {
	required, allowed = map[string]bool{}, map[string]bool{}
	for _, t := range doctorBaseTools {
		required[t], allowed[t] = true, true
	}
	if mode, err := permissionRelayMode(env); err == nil && mode != "off" {
		required["reply_permission"], allowed["reply_permission"] = true, true
	}
	if pcfg, err := projects.FromEnv(env); err == nil && pcfg != nil {
		required["list_projects"], allowed["list_projects"] = true, true // ADR-033 S1: the read-only registry listing
		if onboardingEnabled(env, uid, pcfg, readOnly) {
			required["onboard_repository"], allowed["onboard_repository"] = true, true // ADR-033 S2: a writer whose clone root is an onboard lifecycle root
		}
		if !readOnly {
			allowed["set_workspace_resources"] = true // RESOURCES-BY-JOB part 2: registered where a Docker workspace runtime sizes workspaces, so allowed, never required
		}
		if publishOn(env) && !readOnly {
			required["publish_branch"], allowed["publish_branch"] = true, true
			required["catch_up_branch"], allowed["catch_up_branch"] = true, true // ADR-022 A3 PUB-1: a writer with publish.enabled (a process that cannot register it refuses to start)
		}
	}
	if cfg, overlayDir, err := lifecycleConfig(env, uid); err == nil && cfg != nil {
		required["list_catalog"], allowed["list_catalog"] = true, true
		if !readOnly {
			required["create_session"], allowed["create_session"] = true, true
			if overlayDir != "" {
				for _, t := range doctorArchiveTools {
					allowed[t] = true
				}
			}
		}
	}
	return required, allowed
}

// checkSmoke is the bounded handshake (D30 Q9): initialize and tools/list against the already-running local
// service. It sends no prompt and mutates nothing. The token is read through readSecret and never printed.
func checkSmoke(rep *report, ld *loaded, env func(string) string, cfg ingress, d doctorDeps, ctx context.Context) {
	if cfg.remote != nil {
		rep.unverified("smoke: only the local endpoint is exercised; this is remote mode")
		return
	}
	if unresolved(ld, "token.credential") {
		rep.unverified("smoke: the token is a systemd credential that is not visible here")
		return
	}
	if env("CIRAK_TOKEN") == "" && env("CIRAK_TOKEN_FILE") == "" {
		rep.unverified("smoke: no token source is visible to this process")
		return
	}
	token, err := readSecret(env, "CIRAK_TOKEN")
	if err != nil {
		rep.refuse("smoke: %v", err)
		return
	}
	endpoint := "http://" + cfg.addr + "/mcp"
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	names, err := d.smoke(cctx, endpoint, token)
	if err != nil {
		rep.warn("smoke: no answer from %s (is the service running? start it, then run this again)", endpoint)
		return
	}
	required, allowed := expectedTools(env, d.serviceUID(), cfg.readOnly)
	got := map[string]bool{}
	for _, n := range names {
		got[n] = true
	}
	var missing, extra []string
	for n := range required {
		if !got[n] {
			missing = append(missing, n)
		}
	}
	for n := range got {
		if !allowed[n] {
			extra = append(extra, n)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	switch {
	case len(missing) > 0:
		rep.refuse("smoke: tools/list lacks %v (daemon older than this binary? restart it)", missing)
	case len(extra) > 0:
		rep.refuse("smoke: tools/list shows a wider surface than configured: %v", extra)
	default:
		rep.ok("smoke: initialize and tools/list answered, %d tools (%d required by the configuration), no prompt sent", len(names), len(required))
	}
}

// ---- production wiring ----

func productionDoctor(args []string, getenv func(string) string, environ []string, stdout, stderr io.Writer) int {
	return runDoctor(args, productionDoctorDeps(getenv, environ, stdout, stderr))
}

func productionDoctorDeps(getenv func(string) string, environ []string, stdout, stderr io.Writer) doctorDeps {
	return doctorDeps{
		procNet: prodProcNet,
		getenv:  getenv, environ: environ, uid: os.Geteuid(), now: time.Now, stdout: stdout, stderr: stderr,
		showUnit: prodShowUnit, readFile: osReadEnvFile, openCode: liveOpenCode, dial: dialOnce, smoke: smokeCall,
		stageDir: prodStageDir, random: rand.Reader, userName: currentUserName(), claudeRun: execFixed, stdin: os.Stdin, sysctl: prodSysctl, adminReport: admin.Probe, ocData: ocdata.OS{},
		claudeManaged: prodManagedSettingsFS(),
		stopReason: func(ctx context.Context) stopReport {
			s := &service{d: productionServiceDeps(getenv)}
			return s.stopReason(ctx)
		},
		consoleLine: func(ctx context.Context) (string, bool) {
			s := &service{d: productionServiceDeps(getenv)}
			c, ok := s.consoleUnit(ctx)
			if !ok {
				return "", false
			}
			return consoleStatusLine(c), c.Down()
		},
	}
}

// prodShowUnit is the one command the doctor runs: the read-only `systemctl show` of a unit's environment, its
// service account, its state and its credential directives.
func prodShowUnit(ctx context.Context, name string) (string, error) {
	if !unitNamePattern.MatchString(name) {
		return "", errors.New("invalid unit name")
	}
	out, err := exec.CommandContext(ctx, "systemctl", "show", "-p", "Environment", "-p", "EnvironmentFiles", "-p", "UnsetEnvironment", "-p", "User", "-p", "Group", "-p", "ActiveState", "-p", "MainPID", "-p", "LoadCredential", "-p", "LoadCredentialEncrypted", "-p", "SetCredential", "-p", "SetCredentialEncrypted", "--", name).Output()
	return string(out), err
}

func dialOnce(network, addr string, timeout time.Duration) error {
	c, err := net.DialTimeout(network, addr, timeout)
	if err != nil {
		return err
	}
	return c.Close()
}

// liveOpenCode makes the two reads of the Bridge's own client: GET /session/status and GET /session.
func liveOpenCode(ctx context.Context, baseURL, username, password string) openCodeLive {
	c, err := opencode.New(baseURL, username, password)
	if err != nil {
		return openCodeLive{}
	}
	read := func(err error) (openCodeLive, bool) {
		var he *opencode.HTTPError
		switch {
		case err == nil:
			return openCodeLive{}, false
		case errors.As(err, &he):
			return openCodeLive{Status: he.Status}, true
		}
		return openCodeLive{}, true
	}
	if _, err := c.Status(ctx); err != nil {
		r, _ := read(err)
		return r
	}
	if _, err := c.List(ctx); err != nil {
		r, _ := read(err)
		return r
	}
	return openCodeLive{OK: true}
}

// smokeCall is initialize + tools/list through the SDK client. It sends nothing else.
func smokeCall(ctx context.Context, endpoint, token string) ([]string, error) {
	sess, err := mcpclient.Connect(ctx, endpoint, token)
	if err != nil {
		return nil, err
	}
	defer sess.Close()
	res, err := sess.ListTools(ctx, nil)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, t := range res.Tools {
		names = append(names, t.Name)
	}
	return names, nil
}

// doctorIdentity names who runs the check and in which scope (D40: every user has an independent Cirak, root
// included): the invoking user and uid, and either their own setup or the unit whose account the checks are made as.
// root gets the one-line notice too.
func doctorIdentity(d doctorDeps, o doctorOptions) string {
	who := fmt.Sprintf("uid %d", d.uid)
	if d.userName != "" {
		who = fmt.Sprintf("%s (uid %d)", d.userName, d.uid)
	}
	scope := "your own setup (per-user config and state)"
	if o.fromUnit != "" {
		scope = "system unit " + o.fromUnit + " (the checks are made as its account)"
	}
	line := "user: " + who + "; scope: " + scope
	if d.uid == 0 {
		line += "; " + rootWarning
	}
	return line
}

// checkOpenCodeData is the OpenCode data check of task #1090: the service user's OpenCode data directory is private (0700, its database files 0600),
// its database is under 2 GiB and under 25 % free pages. It reads the modes and the first 100 bytes of opencode.db, never a row or another file.
func checkOpenCodeData(rep *report, env func(string) string, srcHome func() (string, error), d doctorDeps) {
	if d.ocData == nil {
		return
	}
	home := srcHome
	if d.ocHome != nil {
		home = d.ocHome
	}
	dir, err := ocdata.Dir(env, home)
	if err != nil {
		rep.unverified("opencode data: %v", err)
		return
	}
	for _, f := range ocdata.Inspect(dir, d.serviceUID(), d.ocData) {
		switch f.Level {
		case ocdata.Refuse:
			rep.refuse("%s", f.Msg)
		case ocdata.Warn:
			rep.warn("%s", f.Msg)
		case ocdata.Unverified:
			rep.unverified("%s", f.Msg)
		default:
			rep.ok("%s", f.Msg)
		}
		if f.Fix != nil {
			rep.data = append(rep.data, *f.Fix)
		}
	}
}

// fixOpenCodeData is `doctor --fix` for the OpenCode data findings: the same y/N prompt, --yes and --dry-run as fixChain, and the change is
// security.FixPrivate (group and other bits removed through the checked descriptor, never through a link, only for a path of the service user).
func fixOpenCodeData(fixes []ocdata.Fix, o doctorOptions, d doctorDeps, answers *bufio.Reader) int {
	if len(fixes) == 0 {
		return 0
	}
	fixed := 0
	for _, f := range fixes {
		switch {
		case o.dryRun:
			fmt.Fprintf(d.stdout, "would chmod go-rwx %s (mode %04o)\n", f.Path, f.Mode)
			continue
		case !o.yes:
			fmt.Fprintf(d.stdout, "chmod go-rwx %s? [y/N] ", f.Path)
			line, _ := answers.ReadString('\n')
			fmt.Fprintln(d.stdout)
			if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
				fmt.Fprintf(d.stdout, "skipped: %s (still offending)\n", f.Path)
				continue
			}
		}
		before, after, err := security.FixPrivate(f.Path, d.serviceUID(), f.Dir)
		if err != nil {
			fmt.Fprintf(d.stdout, "not fixed: %v\n", err)
			continue
		}
		fixed++
		fmt.Fprintf(d.stdout, "fixed: %s %04o -> %04o\n", f.Path, before, after)
	}
	return fixed
}

// aclRootsQuiet is acl.roots as the configuration check resolves them, without printing its lines a second time.
func aclRootsQuiet(env func(string) string, d doctorDeps) []string {
	roots, _ := checkACL(&report{out: io.Discard}, env, d.serviceUID(), d.unit)
	return roots
}
