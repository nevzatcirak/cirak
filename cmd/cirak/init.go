package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/admin"
	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/security"
)

// `cirak init` core (ADR-027 section 2, slice S2): detect OpenCode, check the workspace roots, generate a
// token, write the config and the lifecycle file, and print the connector values and the smoke steps. It
// installs no service by itself (S3 adds --install-service) and, with --remote (S4), writes remote mode.
//
// init writes ONLY the explicit target paths, never follows a symlink, and never applies chown, chmod or
// setfacl: where a fix needs them it PRINTS the exact command. The token is shown once, on a terminal only.

const initUsage = `usage: cirak init [--yes] [--local | --remote] [--listen addr] [--root path]... [--session id]... [--opencode-url url]
                  [--service-user name] [--config path] [--token-file path] [--expires RFC3339]
                  [--lifecycle-root path]... [--advanced] [--force]
                  [--all-detected | --allow-model provider/model]... [--allow-agent name]...
                  [--remote --tls-cert path --tls-key path --public-origin https://host --principal name]
                  [--install-service [--launch-daemon] [--claude-home path]] [--no-service] [--claude]
       cirak init --update-claude-pin [--config path] [--yes] [--force]

Interactive by default (a terminal is required): init finds an OpenCode server owned by you on loopback, takes the
current directory as the workspace root, picks the first free loopback port from 8080, shows one summary and
accepts it on Enter. --yes never prompts and needs --root and --token-file (and, with --remote, --tls-cert, --tls-key, --public-origin and --principal). A token is generated
only when --token-file names a NEW file; an existing file is referenced. --remote writes remote mode: the Bridge
needs a TLS certificate and key (there is no plaintext fallback), an HTTPS public origin, a named principal and a
token deadline; init never opens a firewall or edits a proxy. --install-service renders a systemd unit (linux) or a
launchd plist (macOS) and places it only where you can write it, otherwise it prints the install command; init
never starts or loads a service. init reads the selected OpenCode server's /config, /config/providers and /agent on
every run (read-only, no prompt); a credential is sent only after the listener-owner check, and the detected inventory
is shown, not written.
--claude (ADR-021 A1, single-user Claude Code) writes the harness.claude section
for the claude binary found on PATH when it is logged in with a subscription; until the D41 canary evidence exists it is
the explicit opt-in, and without it init only reports what it found: to report it, init runs the trusted
claude binary found on PATH (claude --version and claude auth status) and opencode debug paths, read-only, with a
scrubbed environment; whether auth status touches the network is not documented. A root caller is never offered the mode.
--update-claude-pin re-detects claude and, after the restart guard and a [y/N] (--yes answers it), rewrites only
harness.claude.versions and harness.claude.command of the existing config; the old and new version and path
are printed first (a changed path with a WARNING line).
`

// Defaults of section 2 item 3: 64 characters, 7 days, and the pair written explicitly.
// serviceLockDir is the persistent writer lock directory of a service user (ADR-027 section 2 item 5); a
// variable only so a test can point it at a temp directory.
var serviceLockDir = "/var/lib/cirak/writer-locks"

const (
	tokenChars      = 64
	tokenValidity   = 7 * 24 * time.Hour
	tokenMaxLife    = "168h"
	defaultListen   = "127.0.0.1:8080"
	defaultOpenCode = "http://127.0.0.1:4096"
)

type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

// initOptions are the parsed arguments.
type initOptions struct {
	yes, local, remote, force bool
	installService, noService bool
	showToken                 bool
	advanced                  bool
	claude, updateClaudePin   bool // ADR-021 A1 S1: the explicit pre-canary opt-in, and the re-pin command
	launchDaemon              bool
	claudeHome                string
	listen, opencodeURL       string
	opencodePwFile            string
	serviceUser, configPath   string
	tokenFile, expires        string
	tlsCert, tlsKey           string
	publicOrigin, principal   string
	roots, sessions           listFlag
	lifecycleRoots            listFlag
	allDetected               bool
	allowModels, allowAgents  listFlag
}

func parseInitFlags(args []string, stderr io.Writer) (*initOptions, error) {
	o := &initOptions{}
	fs := flag.NewFlagSet("cirak init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.BoolVar(&o.yes, "yes", false, "never prompt; every non-secret answer is a flag")
	fs.BoolVar(&o.local, "local", false, "local mode (the default)")
	fs.BoolVar(&o.remote, "remote", false, "remote mode: TLS certificate and key, an HTTPS public origin and a named principal")
	fs.StringVar(&o.listen, "listen", "", "listen address (loopback)")
	fs.Var(&o.roots, "root", "workspace root (repeatable)")
	fs.Var(&o.sessions, "session", "native session ID (repeatable; optional: without it every session under a root is usable, ADR-029 A1)")
	fs.Var(&o.lifecycleRoots, "lifecycle-root", "lifecycle root that lets Chat create sessions (repeatable; default none)")
	fs.StringVar(&o.opencodeURL, "opencode-url", "", "OpenCode base URL (loopback)")
	fs.StringVar(&o.opencodePwFile, "opencode-password-file", "", "a 0600 file with the OpenCode password (with --opencode-url it is used even for a server of another user, after a notice; the user name is OPENCODE_SERVER_USERNAME, default opencode)")
	fs.StringVar(&o.serviceUser, "service-user", "", "the user the service runs as (empty: you, local mode)")
	fs.StringVar(&o.configPath, "config", "", "config file to write")
	fs.StringVar(&o.tokenFile, "token-file", "", "token file; generated when it does not exist")
	fs.StringVar(&o.expires, "expires", "", "rotation deadline, RFC3339, within 168h")
	fs.StringVar(&o.tlsCert, "tls-cert", "", "TLS certificate file (remote mode)")
	fs.StringVar(&o.tlsKey, "tls-key", "", "TLS key file (remote mode; a private regular file)")
	fs.StringVar(&o.publicOrigin, "public-origin", "", "the HTTPS origin Claude Chat reaches (remote mode), for example https://bridge.example")
	fs.StringVar(&o.principal, "principal", "", "the named principal of the remote token (remote mode)")
	fs.BoolVar(&o.installService, "install-service", false, "write a systemd unit (linux) or a launchd plist (macOS); never starts it")
	fs.BoolVar(&o.noService, "no-service", false, "install no service (the default)")
	fs.BoolVar(&o.launchDaemon, "launch-daemon", false, "macOS: a system LaunchDaemon instead of the user LaunchAgent (needs --service-user)")
	fs.StringVar(&o.claudeHome, "claude-home", "", "render the unit for a Claude Code adapter with this HOME (no NoNewPrivileges)")
	fs.BoolVar(&o.showToken, "show-token", false, "print the new token once on this terminal (default: ask; never with --yes)")
	fs.BoolVar(&o.advanced, "advanced", false, "also ask the lifecycle root where Chat may create sessions")
	fs.BoolVar(&o.force, "force", false, "replace an existing config (a backup is made); with --update-claude-pin: override the restart guard")
	fs.BoolVar(&o.claude, "claude", false, "write the single-user Claude Code section (ADR-021 A1; the explicit opt-in until the D41 canary evidence exists)")
	fs.BoolVar(&o.updateClaudePin, "update-claude-pin", false, "re-detect claude and re-pin its version and path in the existing config (writes only those two keys)")
	fs.BoolVar(&o.allDetected, "all-detected", false, "write every detected OpenCode model and visible primary agent (explicit widening)")
	fs.Var(&o.allowModels, "allow-model", "exact provider/model to add to the OpenCode allowlist (repeatable)")
	fs.Var(&o.allowAgents, "allow-agent", "exact detected visible primary agent to add to the OpenCode allowlist (repeatable)")
	fs.Usage = func() { fmt.Fprint(stderr, initUsage); fs.PrintDefaults() }
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if fs.NArg() != 0 {
		return nil, errors.New("unexpected argument " + fs.Arg(0))
	}
	switch {
	case !o.remote && (o.tlsCert != "" || o.tlsKey != "" || o.publicOrigin != "" || o.principal != ""):
		return nil, errors.New("--tls-cert, --tls-key, --public-origin and --principal need --remote (a certificate alone never switches a local setup to remote)")
	case o.installService && o.noService:
		return nil, errors.New("--install-service and --no-service are exclusive")
	case (o.launchDaemon || o.claudeHome != "") && !o.installService:
		return nil, errors.New("--launch-daemon and --claude-home need --install-service")
	case o.showToken && o.yes:
		return nil, errors.New("--show-token needs a terminal and an answer of yours: it cannot be combined with --yes (--yes never prints a token)")
	case o.local && o.remote:
		return nil, errors.New("--local and --remote are exclusive")
	case o.claude && o.updateClaudePin:
		return nil, errors.New("--claude and --update-claude-pin are exclusive")
	case o.updateClaudePin && fs.NFlag() != countFlags(fs, "update-claude-pin", "config", "yes", "force"):
		return nil, errors.New("--update-claude-pin takes only --config, --yes and --force")
	case o.claude && o.claudeHome != "":
		return nil, errors.New("--claude and --claude-home are exclusive: --claude-home is the two-user adapter's HOME (single-user Claude Code runs as the invoking user and needs no sudo child)")
	case o.allDetected && o.yes:
		return nil, errors.New("--all-detected cannot be combined with --yes: it widens to every detected model and visible primary agent and needs the summary to be shown; use --allow-model/--allow-agent for a non-interactive choice")
	}
	return o, nil
}

// countFlags counts how many of the named flags were set on the command line.
func countFlags(fs *flag.FlagSet, names ...string) int {
	n := 0
	fs.Visit(func(f *flag.Flag) {
		for _, name := range names {
			if f.Name == name {
				n++
			}
		}
	})
	return n
}

// userInfo is the service user as the ownership rules need it.
type userInfo struct {
	Name, Group string
	UID, GID    int
	GIDs        []int // every group of the user
}

// openCodeProbe is the result of the OpenCode detection.
type openCodeProbe struct {
	Reachable    bool
	Unauthorized bool
}

// initDeps is every side effect of init, injected: tests use temp directories and fakes only.
type initDeps struct {
	getenv         func(string) string
	stdin          io.Reader
	stdout, stderr io.Writer
	isTTY          bool // standard input is a terminal
	outTTY         bool // standard output is a terminal: the token value is shown only then
	uid, gid       int
	now            func() time.Time
	random         io.Reader
	lookup         func(name string) (userInfo, error) // "" is the invoking user
	probe          func(ctx context.Context, baseURL, username, password string) openCodeProbe
	routing        func(ctx context.Context, baseURL, username, password string, recheck func() error) (routingInventory, error)
	readPassword   func(r *bufio.Reader) (string, error)   // reads one line through the wizard's own reader
	run            func(name string, args ...string) error // only the read-only sudo -u <user> test -r/-x probe
	stageDir       func() (string, error)
	home           func() (string, error)
	goos           string                               // runtime.GOOS: which service kind is possible
	executable     func() (string, error)               // the path of this binary, for a launchd plist
	makeTemp       func(pattern string) (string, error) // a private temporary directory (the generated-config check)
	// ADR-029 slice S2 (detection): who owns the loopback listener on a port, the current directory, and the
	// first free loopback port from a start. All three are injected so a test needs no socket and no /proc.
	listenOwner func(port int) ownerState
	getwd       func() (string, error)
	freePort    func(start int) (int, error)
	// R2-3 / R2-4 (rc.2): the loopback ports the invoking user's own processes listen on (any port, not only
	// 4096..4110), and whether the invoking user can write a directory (a test cannot make a directory unwritable
	// for root). Nil ownPorts finds nothing more than the range scan; nil canWrite is the real access(2) test.
	ownPorts func(ctx context.Context) []ownPort
	canWrite func(dir string) bool
	// listenUID is the uid that owns the listener on a port (-1: nobody or unknown, -2: more than one); the
	// approval of a foreign listener is bound to it (R672-FIX-1, #673 P3-1, #674 F4). Nil: -1 always.
	listenUID func(port int) int
	// ADR-021 A1 S1 (detection of the single-user Claude mode and the re-pin). A nil claudeLookPath switches the
	// detection off, so a test of an unrelated init path never looks for, or runs, a real claude.
	claudeLookPath func(string) (string, error)
	claudeRun      claudeRunner // nil: execFixed
	loadService    func(serveFlags) (serviceConfig, error)
	inFlight       func(ctx context.Context, socket string) (int, error)
}

// runInit is the "init" subcommand.
func runInit(args []string, d initDeps) int {
	o, err := parseInitFlags(args, d.stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintln(d.stderr, "init:", err)
		return 2
	}
	if o.updateClaudePin {
		return runUpdateClaudePin(o, d)
	}
	w := &wizard{d: d, o: o, in: bufio.NewReader(d.stdin)}
	if err := w.run(); err != nil {
		var ue *usageError
		if errors.As(err, &ue) {
			fmt.Fprintln(d.stderr, "init:", err)
			return 2
		}
		fmt.Fprintln(d.stderr, "init:", err)
		return 1
	}
	return 0
}

type usageError struct{ msg string }

func (e *usageError) Error() string { return e.msg }

func usagef(format string, a ...any) error { return &usageError{fmt.Sprintf(format, a...)} }

type wizard struct {
	d  initDeps
	o  *initOptions
	in *bufio.Reader

	svc       userInfo
	sameUser  bool // the invoking uid is the service uid: init writes the final files itself
	operator  bool // no --service-user: local mode, the files are the operator's
	listen    string
	ocURL     string
	cfgPath   string
	cfgDir    string
	tokenPath string
	pwPath    string
	lcPath    string
	lockDir   string

	token       string // the newly generated token (never persisted anywhere but its file)
	newToken    bool
	expires     time.Time
	ocUser      string
	ocPwFile    string // the existing password file the config will reference
	typedPw     string // a password typed after a 401: goes to pwPath only
	tokenShown  bool
	stagedToken string // set when the new token was only staged, not yet at its final path
	svcKind     string // "", systemd, systemd-dropin, launchd-agent, launchd-daemon
	svcFiles    []svcFile
	svcStage    string // a staging directory made only for the service files
	stagedFlow  bool   // the service files are staged beside the config files (the staged config flow)
	logDir      string // the LaunchAgent log directory init creates

	// ADR-029 S2: how the OpenCode URL was decided and whether a credential may be sent to it.
	replacedCfg  bool             // an existing config was replaced (with a backup): a running service still has the old one (R2-9)
	replaceAsked bool             // the operator already answered the replace question at the start (R2-5)
	adminSock    string           // the per-user admin socket init configures (R2-7), "" when it cannot
	urlExplicit  bool             // the URL came from --opencode-url or OPENCODE_URL, not from detection or a typed answer (D40)
	typedURL     string           // a URL typed at the summary's opencode edit: never explicit, whatever the flags say (R672-FIX-1)
	sendFile     bool             // a FILE credential may go to a listener that is not the invoking user's (D40)
	sendTyped    bool             // a TYPED password may go to it (its own y/N, R672-FIX-1 F3)
	sendState    ownerState       // the owner state that was approved: a change of hands cancels the approval
	sendUID      int              // the owning uid that was approved (-1 unknown, -2 ambiguous): another uid cancels it
	ocPort       int              // the loopback port of the chosen OpenCode URL (0: unknown)
	ocOwner      ownerState       // who owned that listener when the server was chosen
	ocNote       string           // how the server was chosen and who owns it, for the summary
	routing      routingInventory // ADR-030 S1: read-only /config, /config/providers and /agent inventory
	// ADR-030 S1: what the inventory read established and what the summary must say (never written).
	routingDetected            bool
	routingNote                string
	routingDroppedModels       int
	routingDroppedAgents       int
	routingDefaultModelMissing bool
	routingDefaultAgentMissing bool
	broadOK                    map[string]bool // roots the user confirmed by typing yes

	// ADR-021 A1 S1: what the detection found, whether the Claude section is written, and what goes into it.
	claude     claudeFinding
	claudeOn   bool
	claudeLine string
	claudeWarn string
	claudeDeny []string
	// the OpenCode user-unit secret sources found by init --claude (R3-LIVE #809 R3-2) and the notes about units it could not read
	claudeUnitSecrets, claudeUnitNotes, claudeUnitInfo []string // notes: skipped sources; info: handled, nothing lost
	// the model choice of the summary (R3-LIVE #809 R3-3): "" default only, "all" every detected model, "list" modelList; models only
	modelChoice string
	modelList   []string
	claudeHome  string
}

func (w *wizard) say(format string, a ...any) { fmt.Fprintf(w.d.stdout, format+"\n", a...) }

// ask prompts for one line; an empty answer takes def.
func (w *wizard) ask(label, def string) (string, error) {
	if def != "" {
		fmt.Fprintf(w.d.stdout, "%s [%s]: ", label, def)
	} else {
		fmt.Fprintf(w.d.stdout, "%s: ", label)
	}
	line, err := w.in.ReadString('\n')
	if err != nil && line == "" {
		return "", errors.New("input ended before the answer to: " + label)
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return def, nil
	}
	return line, nil
}

func (w *wizard) askList(label string) ([]string, error) {
	var out []string
	for {
		v, err := w.ask(label+" (empty to finish)", "")
		if err != nil {
			return nil, err
		}
		if v == "" {
			return out, nil
		}
		out = append(out, v)
	}
}

func (w *wizard) askYes(label string) (bool, error) {
	v, err := w.ask(label+" [y/N]", "")
	return strings.EqualFold(v, "y") || strings.EqualFold(v, "yes"), err
}

func (w *wizard) run() error {
	o := w.o
	if !o.yes && !w.d.isTTY {
		return usagef("interactive init needs a terminal; use --yes with --root and --token-file")
	}
	if o.yes {
		var missing []string
		if len(o.roots) == 0 {
			missing = append(missing, "--root")
		}
		if o.tokenFile == "" {
			missing = append(missing, "--token-file")
		}
		if o.remote {
			for flagName, v := range map[string]string{"--tls-cert": o.tlsCert, "--tls-key": o.tlsKey, "--public-origin": o.publicOrigin, "--principal": o.principal} {
				if v == "" {
					missing = append(missing, flagName)
				}
			}
			sort.Strings(missing)
		}
		if len(missing) > 0 {
			return usagef("--yes never prompts: %s required", strings.Join(missing, ", "))
		}
	}
	if err := w.resolveUser(); err != nil {
		return err
	}
	if err := w.resolvePaths(); err != nil {
		return err
	}
	if o.claude && !w.sameUser {
		// ADR-021 A1: there is no second account in this mode; refused before any root or service-user check
		return errors.New("--claude: single-user Claude Code runs as the invoking user; it cannot be combined with a different --service-user")
	}
	if err := w.checkExistingConfig(); err != nil {
		return err
	}
	if !o.yes {
		if err := w.interview(); err != nil {
			return err
		}
	}
	if err := w.rejectUnsafePaths(); err != nil {
		return err
	}
	if err := w.planService(); err != nil {
		return err
	}
	w.resolveListen()
	if err := security.ValidateListen(w.listen, o.remote); err != nil {
		if o.remote {
			return fmt.Errorf("--listen: %w", err)
		}
		return fmt.Errorf("--listen: %w (use --remote for a private address)", err)
	}
	if err := w.parseExpiry(); err != nil {
		return err
	}
	if err := w.checkRemote(); err != nil {
		return err
	}
	if err := w.checkBroadRoots(); err != nil {
		return err
	}
	if err := w.resolveOpenCode(); err != nil {
		return err
	}
	w.detectRouting()
	if err := w.checkRoots(); err != nil {
		return err
	}
	if err := w.resolveClaude(context.Background()); err != nil {
		return err
	}
	if !o.yes {
		if err := w.confirmSummary(); err != nil {
			return err
		}
	}
	if err := w.prepareToken(); err != nil {
		return err
	}
	cfg, lc, err := w.render()
	if err != nil {
		return err
	}
	if !w.sameUser {
		return w.stage(cfg, lc)
	}
	if err := w.write(cfg, lc); err != nil {
		return err
	}
	if err := w.placeServiceFiles(""); err != nil {
		return err
	}
	return w.finish()
}

// rejectUnsafePaths refuses, before anything is probed, written or printed, a path that holds a newline, a
// carriage return or a NUL: init prints these paths inside commands for root, and such a character cannot be
// shown on one line safely even when quoted.
func (w *wizard) rejectUnsafePaths() error {
	all := append(append([]string(nil), w.o.roots...), w.o.lifecycleRoots...)
	all = append(all, w.cfgPath, w.tokenPath, w.lcPath, w.pwPath, w.lockDir, w.o.tlsCert, w.o.tlsKey)
	for _, p := range all {
		if strings.ContainsAny(p, "\n\r\x00") {
			return usagef("a path contains a newline, a carriage return or a NUL: refused before anything was written")
		}
	}
	return nil
}

// resolveUser finds the service user. With no --service-user the service is the invoking user (local mode).
func (w *wizard) resolveUser() error {
	u, err := w.d.lookup(w.o.serviceUser)
	if err != nil {
		if w.o.serviceUser != "" {
			return fmt.Errorf("--service-user %s: %w", w.o.serviceUser, err)
		}
		return fmt.Errorf("cannot look up the invoking user: %w", err)
	}
	w.svc, w.operator = u, w.o.serviceUser == ""
	w.sameUser = u.UID == w.d.uid
	return nil
}

func (w *wizard) resolvePaths() error {
	home, herr := w.d.home()
	cfgDir := ""
	if w.o.configPath != "" {
		cfgDir = filepath.Dir(w.o.configPath)
		w.cfgPath = w.o.configPath
	} else if !w.operator {
		cfgDir, w.cfgPath = "/etc/cirak", "/etc/cirak/config.json"
	} else {
		base := w.d.getenv("XDG_CONFIG_HOME")
		if base == "" {
			if herr != nil || home == "" {
				return usagef("cannot find a home directory: pass --config")
			}
			base = filepath.Join(home, ".config")
		}
		cfgDir = filepath.Join(base, "cirak")
		w.cfgPath = filepath.Join(cfgDir, "config.json")
	}
	w.cfgDir = cfgDir
	w.tokenPath = w.o.tokenFile
	if w.tokenPath == "" && w.o.yes == false {
		w.tokenPath = filepath.Join(cfgDir, "token")
	}
	w.pwPath = filepath.Join(cfgDir, "opencode-password")
	w.lcPath = filepath.Join(cfgDir, "lifecycle.json")
	if w.operator {
		state := w.d.getenv("XDG_STATE_HOME")
		if state == "" {
			if herr != nil || home == "" {
				return usagef("cannot find a home directory for the writer lock: pass --config under a directory you own")
			}
			state = filepath.Join(home, ".local", "state")
		}
		w.lockDir = filepath.Join(state, "cirak", "writer-locks")
		w.adminSock = w.adminSocketPath(state)
	} else {
		w.lockDir = serviceLockDir
	}
	for name, p := range map[string]string{"--config": w.cfgPath, "--token-file": w.tokenPath, "the writer lock directory": w.lockDir} {
		if p != "" && (!filepath.IsAbs(p) || filepath.Clean(p) != p) {
			return usagef("%s must be an absolute canonical path", name)
		}
	}
	return nil
}

// interview asks for what the flags did not give (a terminal only). ADR-029: the OpenCode URL, the credentials,
// the listen port and the lifecycle root are not asked here (detected, defaulted or behind --advanced); what is
// left is the workspace root (default: the current directory). The session list is optional (ADR-029 A1, S1): a session
// is usable when its live directory is under a root, and --session adds an explicit list as a tightening.
func (w *wizard) interview() error {
	o := w.o
	var err error
	if len(o.roots) == 0 {
		root, err := w.askRoot()
		if err != nil {
			return err
		}
		o.roots = []string{root}
	}
	if len(o.roots) == 0 {
		return usagef("at least one workspace root is required")
	}
	if o.remote {
		w.say("Remote mode: the Bridge itself needs a TLS certificate and key (there is no plaintext fallback); a reverse proxy may terminate the client TLS and forward over verified TLS to this backend.")
		for _, q := range []struct {
			label string
			dst   *string
		}{{"TLS certificate file", &o.tlsCert}, {"TLS key file", &o.tlsKey}, {"Public origin (https://host)", &o.publicOrigin}, {"Principal name", &o.principal}} {
			if *q.dst == "" {
				if *q.dst, err = w.ask(q.label, ""); err != nil {
					return err
				}
			}
		}
	}
	if o.advanced && len(o.lifecycleRoots) == 0 {
		if o.lifecycleRoots, err = w.askList("Lifecycle root where Chat may create sessions (default none)"); err != nil {
			return err
		}
	}
	return nil
}

func (w *wizard) parseExpiry() error {
	now := w.d.now().UTC().Truncate(time.Second)
	if w.o.expires == "" {
		w.expires = now.Add(tokenValidity)
		return nil
	}
	t, err := time.Parse(time.RFC3339, w.o.expires)
	if err != nil {
		return usagef("--expires must be RFC3339")
	}
	if !t.After(now) || t.After(now.Add(tokenValidity)) {
		return usagef("--expires must be in the future and within %s (limits.token_max_lifetime)", tokenMaxLife)
	}
	w.expires = t.UTC()
	return nil
}

// validateOpenCodeURL applies the daemon's own OpenCode base-URL rule (loopback only, no userinfo, path, query
// or fragment) before anything is probed, printed or written. The URL may carry a credential, so a diagnostic
// shows it only in the redacted form of `config check --print-effective`.
func validateOpenCodeURL(raw string) error {
	if _, err := opencode.New(raw, "", ""); err != nil {
		return usagef("--opencode-url (%s) is not a valid OpenCode base URL: %v (loopback http or https only; no credentials, path, query or fragment)", openCodeURLText(raw), err)
	}
	return nil
}

// checkRoots applies section 2 item 2 to every workspace and lifecycle root. A failure prints the exact fix and
// stops before anything is written; init never applies the fix.
func (w *wizard) checkRoots() error {
	var bad []string
	for _, r := range append(append([]string(nil), w.o.roots...), w.o.lifecycleRoots...) {
		problems := w.rootProblems(r)
		if len(problems) == 0 {
			if w.svc.Name == "root" {
				w.say("root %s: ok (owned by root, readable and traversable by root)", r)
			} else {
				w.say("root %s: ok (owned by root or %s, readable and traversable by %s)", r, w.svc.Name, w.svc.Name)
			}
			continue
		}
		bad = append(bad, r)
		for _, p := range problems {
			w.say("root %s: %s", r, p)
		}
		if w.operator {
			// R2-4: the operator's own files; the service-user advice (a root-owned directory, an ACL) is wrong here
			for _, fix := range w.operatorFixes(r, problems) {
				w.say("  fix (init never applies it): %s", fix)
			}
			continue
		}
		w.say("  fix (init never applies it): chown %s %s && chmod 0710 %s && setfacl -m %s %s", shq("root:"+w.svc.Group), shq(r), shq(r), shq("u:"+w.svc.Name+":rwx"), shq(r))
	}
	if len(bad) > 0 {
		return fmt.Errorf("%d root(s) cannot be used as they are; nothing was written", len(bad))
	}
	return nil
}

func (w *wizard) rootProblems(root string) []string {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root || root == string(filepath.Separator) {
		return []string{"must be an absolute canonical path other than /"}
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return []string{"does not exist"}
	}
	if resolved != root {
		return []string{"is not canonical (a symlink alias is in the path); use " + resolved}
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() {
		return []string{"is not a directory"}
	}
	var out []string
	if owner, ok := rootOwner(info); !ok || (owner != 0 && int(owner) != w.svc.UID) {
		if w.svc.Name == "root" {
			out = append(out, "must be owned by root")
		} else {
			out = append(out, "must be owned by root or "+w.svc.Name)
		}
	}
	if !w.serviceCanReadExec(root, info) {
		out = append(out, w.svc.Name+" needs r-x on it (checked by mode bits; an ACL is not evaluated here)")
	}
	if g, err := os.Lstat(filepath.Join(root, ".git")); err == nil {
		if !w.serviceCanRead(filepath.Join(root, ".git"), g) {
			out = append(out, w.svc.Name+" needs read on its .git")
		}
	}
	return out
}

// serviceCanReadExec: the invoking user's access(2) when the service user is the invoking user; otherwise the
// mode bits for the service user and its groups, then the read-only sudo probe when the operator agrees.
func (w *wizard) serviceCanReadExec(path string, info os.FileInfo) bool {
	if w.sameUser {
		return canReadExec(path)
	}
	if w.svc.UID == 0 || modeAllows(info, w.svc, 0o5) {
		return true
	}
	return w.sudoProbe(path, "-r", "-x")
}

func (w *wizard) serviceCanRead(path string, info os.FileInfo) bool {
	if w.svc.UID == 0 || modeAllows(info, w.svc, 0o4) {
		return true
	}
	if w.sameUser {
		f, err := os.Open(path)
		if err == nil {
			f.Close()
		}
		return err == nil
	}
	return w.sudoProbe(path, "-r")
}

// modeAllows evaluates the owner, group and other bits (want is 4 read, 1 execute, 5 both).
func modeAllows(info os.FileInfo, u userInfo, want os.FileMode) bool {
	owner, ok := fileOwner(info)
	if !ok {
		return false
	}
	perm := info.Mode().Perm()
	if int(owner) == u.UID {
		return perm>>6&want == want
	}
	if g, ok := fileGroup(info); ok {
		for _, id := range append([]int{u.GID}, u.GIDs...) {
			if int(g) == id {
				return perm>>3&want == want
			}
		}
	}
	return perm&want == want
}

// sudoProbe is the optional read-only probe of D30 Q8: `sudo -u <user> test -r|-x <path>`. It is shown to the
// operator, asked first, and only ever test; with --yes it is not run.
func (w *wizard) sudoProbe(path string, tests ...string) bool {
	if w.o.yes || !w.d.isTTY {
		return false
	}
	var cmds []string
	for _, t := range tests {
		cmds = append(cmds, fmt.Sprintf("sudo -u %s test %s %s", shq(w.svc.Name), t, shq(path)))
	}
	w.say("  The mode bits do not grant it. A read-only probe can check an ACL:\n    %s", strings.Join(cmds, "\n    "))
	if ok, err := w.askYes("  Run the probe?"); err != nil || !ok {
		return false
	}
	for _, t := range tests {
		if err := w.d.run("sudo", "-u", w.svc.Name, "test", t, path); err != nil {
			return false
		}
	}
	return true
}

// prepareToken generates a token for a NEW token file, or validates the existing one (section 2 item 3).
func (w *wizard) prepareToken() error {
	if w.tokenPath == "" {
		return usagef("--token-file is required")
	}
	if err := noSymlinkInExistingPrefix(w.tokenPath); err != nil {
		return fmt.Errorf("--token-file: %w", err)
	}
	_, err := os.Lstat(w.tokenPath)
	switch {
	case err == nil:
		env := func(k string) string {
			if k == "CIRAK_TOKEN_FILE" {
				return w.tokenPath
			}
			return ""
		}
		tok, err := readSecret(env, "CIRAK_TOKEN")
		if err != nil {
			return fmt.Errorf("the existing --token-file is not usable: %w", err)
		}
		if min := security.TokenMinLength(7 * 24 * time.Hour); len(tok) < min {
			return fmt.Errorf("the existing --token-file holds a token shorter than %d characters (limits.token_max_lifetime is %s)", min, tokenMaxLife)
		}
		w.say("token: using the existing file %s (not regenerated, not shown)", w.tokenPath)
		return nil
	case errors.Is(err, os.ErrNotExist):
	default:
		return fmt.Errorf("--token-file: %w", unwrapErr(err))
	}
	raw := make([]byte, tokenChars*3/4)
	if _, err := io.ReadFull(w.d.random, raw); err != nil {
		return errors.New("no randomness to generate a token")
	}
	w.token, w.newToken = base64.RawURLEncoding.EncodeToString(raw), true
	if len(w.token) != tokenChars {
		return errors.New("internal: token length")
	}
	return nil
}

// render builds the config and the lifecycle file, both checked with the S1 strict parser before anything is
// written. The config holds file references only, never a secret.
func (w *wizard) render() (cfg, lc []byte, err error) {
	opencodeCfg := map[string]any{"url": w.ocURL}
	models, err := w.selectedModels()
	if err != nil {
		return nil, nil, err
	}
	agents, err := w.selectedAgents()
	if err != nil {
		return nil, nil, err
	}
	if len(models) > 0 {
		opencodeCfg["models"] = models
	}
	if len(agents) > 0 {
		opencodeCfg["agents"] = agents
		// The advisory permission map is written only when the operator explicitly widens the list; a
		// default-only init must pass config check without the advisory warning for the server's default
		// agent (often build, whose edit/bash are allow).
		if w.o.allDetected || len(w.o.allowAgents) > 0 {
			perms := w.selectedAgentPermissions(agents)
			for name, p := range perms {
				// The advisory map records only the agents whose edit/bash are already ask/deny; a
				// permissive build agent is still shown in the summary but is not written as a clean
				// advisory entry (which would make init's own config check warn and fail).
				if (p.Edit != "" && p.Edit != "ask" && p.Edit != "deny") || (p.Bash != "" && p.Bash != "ask" && p.Bash != "deny") {
					delete(perms, name)
				}
			}
			if len(perms) > 0 {
				b, e := json.Marshal(perms)
				if e != nil {
					return nil, nil, e
				}
				opencodeCfg["agent_permissions"] = string(b)
			}
		}
	}
	if w.ocUser != "" && (w.typedPw != "" || w.ocPwFile != "") {
		opencodeCfg["username"] = w.ocUser
	}
	switch {
	case w.typedPw != "":
		opencodeCfg["password_file"] = w.pwPath
	case w.ocPwFile != "":
		opencodeCfg["password_file"] = w.ocPwFile
	}
	writer := map[string]any{"lock_dir": w.lockDir}
	if w.adminSock != "" {
		writer["admin_socket"] = w.adminSock
	}
	tokenCfg := map[string]any{"file": w.tokenPath, "expires": w.expires.Format(time.RFC3339)}
	switch w.tokenSourceKind() {
	case "credential": // the full unit delivers the file as the systemd credential "token"
		tokenCfg = map[string]any{"credential": credentialName, "expires": w.expires.Format(time.RFC3339)}
	case "packaged": // the packaged unit sets CIRAK_TOKEN_FILE itself: the config names neither
		tokenCfg = map[string]any{"expires": w.expires.Format(time.RFC3339)}
	}
	server := map[string]any{"listen": w.listen}
	if w.o.remote {
		server["public_origin"] = w.o.publicOrigin
		server["principal"] = w.o.principal
		server["tls"] = map[string]any{"cert_file": w.o.tlsCert, "key_file": w.o.tlsKey}
	}
	acl := map[string]any{"roots": []string(w.o.roots)}
	if len(w.o.sessions) > 0 {
		// ADR-029 A1: an ABSENT acl.sessions admits by root; a present-empty list is refused by the parser, so the
		// key is written only for an explicit list (an optional tightening).
		acl["sessions"] = []string(w.o.sessions)
	}
	m := map[string]any{
		"server":  server,
		"token":   tokenCfg,
		"harness": map[string]any{"opencode": opencodeCfg},
		"acl":     acl,
		"writer":  writer,
		"limits":  map[string]any{"token_max_lifetime": tokenMaxLife},
	}
	if w.claudeOn {
		m["harness"].(map[string]any)["claude"] = map[string]any{
			"mode": claudeModeSingleUser, "command": w.claude.Path, "versions": w.claude.Version,
			"home": w.claudeHome, "deny_paths": w.claudeDeny,
		}
	}
	if len(w.o.lifecycleRoots) > 0 {
		m["lifecycle"] = map[string]any{"config_file": w.lcPath}
		var roots []map[string]any
		for _, r := range w.o.lifecycleRoots {
			roots = append(roots, map[string]any{"path": r, "modes": []string{"create"}})
		}
		if lc, err = json.MarshalIndent(map[string]any{"roots": roots}, "", "  "); err != nil {
			return nil, nil, err
		}
		lc = append(lc, '\n')
	}
	if cfg, err = json.MarshalIndent(m, "", "  "); err != nil {
		return nil, nil, err
	}
	cfg = append(cfg, '\n')
	if _, err := config.Parse(cfg); err != nil {
		return nil, nil, fmt.Errorf("internal: the generated config does not pass the strict parser: %w", err)
	}
	return cfg, lc, nil
}

// write creates the files in an order that leaves the old config intact on a failure: password, token,
// lifecycle, then the config. Files created by this run are removed if a later step fails.
func (w *wizard) write(cfg, lc []byte) error {
	exists := func(p string) bool { _, err := os.Lstat(p); return err == nil }
	if exists(w.cfgPath) && !w.o.force {
		return fmt.Errorf("%s already exists; --force replaces it (a backup is made)", w.cfgPath)
	}
	if lc != nil && exists(w.lcPath) && !w.o.force {
		return fmt.Errorf("%s already exists; --force replaces it (a backup is made)", w.lcPath)
	}
	if !w.o.yes && w.o.force && !w.replaceAsked && (exists(w.cfgPath) || (lc != nil && exists(w.lcPath))) {
		ok, err := w.askYes("An existing config will be replaced after a backup. Continue?")
		if err != nil || !ok {
			return errors.New("not replaced; nothing was changed")
		}
	}
	if err := w.prepareDirs(); err != nil {
		return err
	}
	var created []string
	type replacedFile struct{ path, backup string }
	var replaced []replacedFile
	undo := func() {
		for i := len(created) - 1; i >= 0; i-- {
			_ = os.Remove(created[i])
		}
		// a file this run replaced goes back to its old bytes (the backup stays)
		for i := len(replaced) - 1; i >= 0; i-- {
			if old, err := readNoFollow(replaced[i].backup); err == nil {
				_ = atomicReplace(replaced[i].path, old, 0o600, w.d.random)
			}
		}
	}
	put := func(path string, data []byte) error {
		if err := createExclusive(path, data, 0o600); err != nil {
			undo()
			return err
		}
		created = append(created, path)
		return nil
	}
	if w.typedPw != "" {
		if err := put(w.pwPath, []byte(w.typedPw+"\n")); err != nil {
			return err
		}
	}
	if w.newToken {
		if err := put(w.tokenPath, []byte(w.token+"\n")); err != nil {
			return err
		}
	}
	replace := func(path string, data []byte) error {
		if !exists(path) {
			return put(path, data)
		}
		backup, err := backupAndReplace(path, data, 0o600, stamp(w.d.now()), w.d.random)
		if err != nil {
			undo()
			return err
		}
		replaced = append(replaced, replacedFile{path, backup})
		if path == w.cfgPath {
			w.replacedCfg = true
		}
		w.say("backup: %s", backup)
		return nil
	}
	if lc != nil {
		if err := replace(w.lcPath, lc); err != nil {
			return err
		}
	}
	if err := replace(w.cfgPath, cfg); err != nil {
		return err
	}
	w.say("wrote %s (mode 0600)", w.cfgPath)
	if lc != nil {
		w.say("wrote %s (mode 0600)", w.lcPath)
	}
	if w.newToken {
		w.say("wrote %s (mode 0600)", w.tokenPath)
	}
	if w.typedPw != "" {
		w.say("wrote %s (mode 0600)", w.pwPath)
	}
	return nil
}

// prepareDirs: the operator's own directories are created 0700; a service user's system directories must
// already exist and be writable, otherwise init prints the install -d command and stops before writing.
func (w *wizard) prepareDirs() error {
	for _, dir := range uniq(filepath.Dir(w.cfgPath), filepath.Dir(w.tokenPath)) {
		if err := checkTargetDir(dir); err == nil {
			continue
		} else if !w.operator {
			w.say("directory %s: %v", dir, err)
			w.say("  create it first (init never applies this): install -d -o %s -g %s -m 0700 %s", shq(w.svc.Name), shq(w.svc.Group), shq(dir))
			return errors.New("a target directory is not ready; nothing was written")
		}
		if err := mkdirPrivate(dir); err != nil {
			return err
		}
	}
	if w.operator {
		if err := mkdirPrivate(w.lockDir); err != nil {
			return err
		}
		if w.adminSock != "" {
			err := ensurePrivateDir(filepath.Dir(w.adminSock), w.d.uid)
			if err != nil && w.offerChainFix(err) {
				err = ensurePrivateDir(filepath.Dir(w.adminSock), w.d.uid)
			}
			if err != nil {
				return fmt.Errorf("the admin socket directory: %w", err)
			}
		}
	} else {
		// A service user's state directory is not created by init either. Written without it, the config could
		// not check clean (the check warns that the lock directory does not exist), so stop before writing.
		exists, err := privateDir(w.lockDir, w.svc.UID)
		if err != nil && w.offerChainFix(err) {
			exists, err = privateDir(w.lockDir, w.svc.UID)
		}
		switch {
		case err != nil:
			w.say("directory %s: %v", w.lockDir, err)
			return errors.New("the writer lock directory is not ready; nothing was written")
		case !exists:
			w.say("directory %s does not exist yet", w.lockDir)
			w.say("  create it first (init never applies this): install -d -o %s -g %s -m 0700 %s", shq(w.svc.Name), shq(w.svc.Group), shq(w.lockDir))
			return errors.New("the writer lock directory is not ready; nothing was written")
		}
	}
	return nil
}

// mkdirPrivate creates the missing directories of dir with mode 0700. The part of the path that already exists
// must be real directories (no symlink); only the missing tail is created.
func mkdirPrivate(dir string) error {
	var missing []string
	existing := dir
	for {
		if _, err := os.Lstat(existing); err == nil {
			break
		}
		missing = append(missing, existing)
		parent := filepath.Dir(existing)
		if parent == existing {
			return fmt.Errorf("%s cannot be created", dir)
		}
		existing = parent
	}
	if err := config.NoSymlinkComponent(existing); err != nil {
		return fmt.Errorf("%s has a symbolic link in its path", existing)
	}
	for i := len(missing) - 1; i >= 0; i-- {
		if err := os.Mkdir(missing[i], 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return fmt.Errorf("cannot create %s: %w", missing[i], unwrapErr(err))
		}
	}
	return checkTargetDir(dir)
}

// removeStagingDir removes a staging directory this run made: it is flat (files only), so every entry is removed
// one by one with os.Remove and then the directory itself. A directory that cannot be emptied is left as it is.
func removeStagingDir(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			return
		}
		_ = os.Remove(filepath.Join(dir, e.Name()))
	}
	_ = os.Remove(dir)
}

// stage handles an invoking uid that is not the service uid: the files are written to a private staging
// directory the invoking user owns, and the exact install commands are printed. init never applies chown.
func (w *wizard) stage(cfg, lc []byte) (err error) {
	// Nothing reaches the operator until the last step that can fail has run: the install commands name a staging
	// directory that a failed run removes, so a failed run prints no command (#557 P3-3).
	realOut := w.d.stdout
	var held bytes.Buffer
	w.d.stdout = &held
	defer func() {
		w.d.stdout = realOut
		if err == nil {
			_, _ = realOut.Write(held.Bytes())
		}
	}()
	// The printed commands run as root: refuse a symlink anywhere in the existing part of every target path
	// BEFORE anything is staged or printed (a missing tail is fine, install -d creates it).
	targets := []string{w.cfgPath}
	if lc != nil {
		targets = append(targets, w.lcPath)
	}
	if w.newToken {
		targets = append(targets, w.tokenPath)
	}
	if w.typedPw != "" {
		targets = append(targets, w.pwPath)
	}
	targets = append(targets, w.lockDir) // printed as "install -d" for root as well
	for _, t := range targets {
		if err := noSymlinkInExistingPrefix(t); err != nil {
			return fmt.Errorf("%w; nothing was staged and no command was printed", err)
		}
	}
	dir, err := w.d.stageDir()
	if err != nil {
		return fmt.Errorf("cannot make a staging directory: %w", err)
	}
	if strings.ContainsAny(dir, "\n\r\x00") {
		// $TMPDIR with a control character: the directory is ours and empty, remove it and refuse
		_ = os.Remove(dir)
		return usagef("the staging directory path contains a newline, a carriage return or a NUL (check TMPDIR): refused before anything was staged")
	}
	// a staging directory that holds the token never outlives a failed run: it is ours, private and just made
	staged := false
	defer func() {
		if !staged {
			removeStagingDir(dir)
			w.stagedToken = ""
		}
	}()
	type item struct {
		name, dst string
		data      []byte
	}
	items := []item{{"config.json", w.cfgPath, cfg}}
	if w.newToken {
		w.stagedToken = filepath.Join(dir, "token")
	}
	if lc != nil {
		items = append(items, item{"lifecycle.json", w.lcPath, lc})
	}
	if w.newToken {
		items = append(items, item{"token", w.tokenPath, []byte(w.token + "\n")})
	}
	if w.typedPw != "" {
		items = append(items, item{"opencode-password", w.pwPath, []byte(w.typedPw + "\n")})
	}
	for _, it := range items {
		if err := createExclusive(filepath.Join(dir, it.name), it.data, 0o600); err != nil {
			return err
		}
	}
	w.say("The invoking user (uid %d) is not the service user %s (uid %d), so init writes nothing the service would refuse.", w.d.uid, w.svc.Name, w.svc.UID)
	w.say("The files are staged in %s (private, mode 0700). Run as root (init never applies these):", shq(dir))
	for _, d := range uniq(filepath.Dir(w.cfgPath), filepath.Dir(w.tokenPath)) {
		w.say("  install -d -o %s -g %s -m 0700 %s", shq(w.svc.Name), shq(w.svc.Group), shq(d))
	}
	w.say("  install -d -o %s -g %s -m 0700 %s", shq(w.svc.Name), shq(w.svc.Group), shq(w.lockDir))
	for _, it := range items {
		w.say("  install -o %s -g %s -m 0600 %s %s", shq(w.svc.Name), shq(w.svc.Group), shq(filepath.Join(dir, it.name)), shq(it.dst))
	}
	if err := w.placeServiceFiles(dir); err != nil {
		return err
	}
	staged = true
	w.say("Then remove the staging directory (it holds the token): rm -r %s", shq(dir))
	w.connector()
	w.say("Then: cirak config check --config %s", shq(w.cfgPath))
	return nil
}

// finish verifies the written config with the S1 check and prints the connector values and smoke steps.
func (w *wizard) finish() error {
	rep := &report{out: w.d.stdout}
	fmt.Fprintln(w.d.stdout, "config check of what was written:")
	env, cleanup, err := w.serviceCheckEnv()
	if err != nil {
		return err
	}
	defer cleanup()
	generatedConfigCheck(rep, serveFlags{config: w.cfgPath}, env, nil, w.d.uid, false)
	switch rep.code() {
	case 0:
		w.say("result: clean")
	case 1:
		w.say("result: warnings (exit 1)")
	default:
		w.say("result: refused (exit 2)")
	}
	w.connector()
	w.say("Next steps:")
	w.say("  1. cirak config check --config %s", shq(w.cfgPath))
	w.say("  2. start it: cirak --config %s", shq(w.cfgPath))
	w.say("  3. smoke: cirak doctor --config %s --smoke (initialize + tools/list against the running service)", shq(w.cfgPath))
	if w.replacedCfg {
		w.say("  The old config was replaced (the backup is kept). If cirak is already running it still uses the old one: run `cirak restart` to apply the new config (it refuses while an execution is in flight).")
	}
	if rep.code() != 0 {
		return errors.New("the generated config does not check clean (see above); fix the cause and run init again with --force")
	}
	return nil
}

// generatedConfigCheck is the S1 check init runs on what it wrote; a variable only so a test can present a
// warning (ADR-027 section 2: init --local passes config check clean, so any nonzero result is a failure).
var generatedConfigCheck = checkConfiguration

// connector prints the Claude connector values (section 2 item 6). The token is shown at most once in the
// whole run, only on a terminal, and only when this run generated it; --yes prints the file path.
func (w *wizard) connector() {
	w.say("Connector values (Claude Chat, custom connector):")
	if w.o.remote {
		w.say("  URL:    %s/mcp", w.o.publicOrigin)
	} else {
		w.say("  URL:    http://%s/mcp", w.listen)
	}
	w.say("  Header: Authorization: Bearer <token>")
	// ADR-029 D (rc.1 finding 5, #117): the token is not printed on its own. On a terminal it is shown when
	// --show-token asks for it or when you answer yes to the question (default no); --yes never prints it.
	onTerminal := w.newToken && w.d.isTTY && w.d.outTTY && !w.o.yes && !w.tokenShown
	switch {
	case onTerminal && (w.o.showToken || (w.stagedToken == "" && w.askShowToken())):
		w.tokenShown = true
		w.say("  Token (shown once, it is in %s and nowhere else; run `set +o history` before you paste it):", w.tokenPath)
		w.say("%s", w.token)
	case w.newToken && !w.o.yes && w.d.isTTY && !w.d.outTTY:
		// stdin is a terminal but stdout is redirected (init | tee log): the value would land in a file
		if w.stagedToken != "" {
			w.say("  Token: staged at %s, and put at %s by the install command above (not printed: standard output is not a terminal)", w.stagedToken, w.tokenPath)
		} else {
			w.say("  Token: read it from %s (not printed: standard output is not a terminal)", w.tokenPath)
		}
	case w.stagedToken != "":
		w.say("  Token: staged at %s, and put at %s by the install command above (it is not printed)", w.stagedToken, w.tokenPath)
	default:
		w.say("  Token: read it from %s (it is not printed)", w.tokenPath)
	}
}

// askShowToken asks, default no, whether to print the token now. An answer that never comes is a no. It is not
// asked in the staged flow, whose output is held until the end (the token is staged and not printed there).
func (w *wizard) askShowToken() bool {
	fmt.Fprint(w.d.stdout, "Show the token now so you can paste it into Claude? [y/N] ")
	line, err := w.in.ReadString('\n')
	if err != nil && line == "" {
		fmt.Fprintln(w.d.stdout)
		return false
	}
	a := strings.ToLower(strings.TrimSpace(line))
	return a == "y" || a == "yes"
}

func uniq(in ...string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

// ---- production wiring ----

func productionInit(args []string, getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer) int {
	return runInit(args, productionDeps(getenv, stdin, stdout, stderr))
}

// productionDeps wires the real process: crypto/rand for the token, the real OpenCode probe, the terminal.
func productionDeps(getenv func(string) string, stdin io.Reader, stdout, stderr io.Writer) initDeps {
	return initDeps{
		getenv: getenv, stdin: stdin, stdout: stdout, stderr: stderr,
		isTTY: stdinIsTerminal(), outTTY: stdoutIsTerminal(), uid: os.Geteuid(), gid: os.Getegid(), now: time.Now, random: rand.Reader,
		lookup: lookupUser, probe: probeOpenCode, routing: probeRoutingWith, readPassword: readPasswordNoEcho,
		run:      prodRun,
		stageDir: func() (string, error) { return os.MkdirTemp("", "cirak-init-") },
		home:     os.UserHomeDir,
		goos:     runtime.GOOS, executable: os.Executable, makeTemp: func(p string) (string, error) { return os.MkdirTemp("", p) },
		listenOwner: productionListenOwner(os.Geteuid()), getwd: os.Getwd, freePort: freeLoopbackPort,
		ownPorts:       productionOwnPorts(os.Geteuid(), runtime.GOOS, prodOutput),
		listenUID:      productionListenUID(),
		claudeLookPath: exec.LookPath, claudeRun: execFixed,
		loadService: productionServiceDeps(getenv).load, inFlight: admin.CallStatus,
	}
}

// prodRun runs the one command init may run: the read-only `sudo -u <user> test -r|-x <path>` probe.
func prodRun(name string, args ...string) error {
	if !sudoProbeAllowed(name, args) {
		return errors.New("init runs only the read-only sudo probe")
	}
	return exec.Command(name, args...).Run()
}

// sudoProbeAllowed is the one command shape init may run: sudo -u <user> test -r|-x <path>.
func sudoProbeAllowed(name string, args []string) bool {
	return name == "sudo" && len(args) == 5 && args[0] == "-u" && args[2] == "test" && (args[3] == "-r" || args[3] == "-x") && args[1] != "" && filepath.IsAbs(args[4])
}

// lookupUser resolves a user by name, or the invoking user for "".
func lookupUser(name string) (userInfo, error) {
	var u *user.User
	var err error
	if name == "" {
		u, err = user.LookupId(strconv.Itoa(os.Geteuid()))
	} else {
		u, err = user.Lookup(name)
	}
	if err != nil {
		return userInfo{}, err
	}
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)
	info := userInfo{Name: u.Username, UID: uid, GID: gid, Group: u.Gid}
	if g, err := user.LookupGroupId(u.Gid); err == nil {
		info.Group = g.Name
	}
	if ids, err := u.GroupIds(); err == nil {
		for _, s := range ids {
			if n, err := strconv.Atoi(s); err == nil {
				info.GIDs = append(info.GIDs, n)
			}
		}
	}
	return info, nil
}

// probeOpenCode is the bounded read the Bridge uses (GET /session/status).
func probeOpenCode(ctx context.Context, baseURL, username, password string) openCodeProbe {
	c, err := opencode.New(baseURL, username, password)
	if err != nil {
		return openCodeProbe{}
	}
	status, err := c.Status(ctx)
	var he *opencode.HTTPError
	switch {
	case err == nil:
		// The OpenCode signature is a real OpenCode answer, not any 200 (review #657 P3-2). An idle server answers
		// `{}` to GET /session/status (only busy and retrying sessions are listed), so the status body alone cannot
		// tell it from a service that answers `200 {}` to everything: the pair of answers does. The status is an
		// object whose keys are session IDs with a type, and GET /session is an array of sessions.
		if !statusShapeOK(status) {
			return openCodeProbe{}
		}
		sessions, lerr := c.List(ctx)
		if lerr != nil || !sessionListShapeOK(sessions) {
			return openCodeProbe{}
		}
		return openCodeProbe{Reachable: true}
	case errors.As(err, &he) && he.Status == 401:
		return openCodeProbe{Unauthorized: true}
	}
	return openCodeProbe{}
}

func statusShapeOK(m map[string]opencode.Status) bool {
	for id, st := range m {
		if !opencode.ValidID(id, "ses") || st.Type == "" {
			return false
		}
	}
	return true
}

func sessionListShapeOK(list []opencode.Session) bool {
	for _, s := range list {
		if !opencode.ValidID(s.ID, "ses") {
			return false
		}
	}
	return true
}

// checkExistingConfig is the first thing init does about the config file (R2-5): an existing config is offered for
// replacement BEFORE any question is asked, so a summary the operator accepts is never silently discarded. --yes
// without --force stops at once; --force asks the same question on a terminal (it is not asked twice).
func (w *wizard) checkExistingConfig() error {
	if fi, err := os.Lstat(w.cfgPath); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		return nil // nothing there, or a symlink: the unsafe-path check refuses it with its own reason
	}
	if w.o.yes {
		if w.o.force {
			return nil
		}
		return fmt.Errorf("%s already exists; --force replaces it (a backup is made); nothing was changed", w.cfgPath)
	}
	q := fmt.Sprintf("%s already exists. Replace it (a backup of the old file is kept)?", w.cfgPath)
	if w.lcPath != "" {
		if lfi, lerr := os.Lstat(w.lcPath); lerr == nil && lfi.Mode()&os.ModeSymlink == 0 {
			// the replacement covers the lifecycle file too (each with a backup; #687 F5)
			q = fmt.Sprintf("%s already exists, and so does the lifecycle file %s. Replace both (a backup of each old file is kept)?", w.cfgPath, w.lcPath)
		}
	}
	ok, err := w.askYes(q)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%s already exists and was not replaced; nothing was changed", w.cfgPath)
	}
	w.o.force, w.replaceAsked = true, true
	return nil
}

// maxSocketPath is the longest unix socket path init configures (sockaddr_un holds 104 bytes on macOS and 108 on
// Linux, the terminating NUL included).
const maxSocketPath = 100

// adminSocketPath is the per-user admin socket of R2-7: $XDG_RUNTIME_DIR/cirak/admin.sock on Linux, else a path under
// the user's state directory (macOS has no XDG_RUNTIME_DIR; a host without one falls back the same way). "" when the
// path would be too long for a unix socket (a note says so and the socket stays unconfigured).
func (w *wizard) adminSocketPath(state string) string {
	p := filepath.Join(state, "cirak", "run", "admin.sock")
	// root's system unit has no RuntimeDirectory=, so a socket under /run/user/0 would vanish at logout (#686 P3-1)
	if rt := w.d.getenv("XDG_RUNTIME_DIR"); w.d.goos != "darwin" && w.d.uid != 0 && rt != "" && filepath.IsAbs(rt) && filepath.Clean(rt) == rt {
		p = filepath.Join(rt, "cirak", "admin.sock")
	}
	if len(p) > maxSocketPath {
		w.say("admin socket: its path (%d bytes) is too long for a unix socket (at most %d); writer.admin_socket is not configured, so the restart guard says in-flight: unknown", len(p), maxSocketPath)
		return ""
	}
	return p
}

// offerChainFix is init's per-component fix (ADR-032 S1, the same as `doctor --fix`): at the first private-path failure it prints the
// offending components and offers chmod go-w for each one the caller owns ([y/N], default No; --yes applies all). A component that is
// not the caller's is named and never changed. It reports whether a fix was applied, so the caller re-checks once; it never
// continues silently.
func (w *wizard) offerChainFix(err error) bool {
	var ce *security.ChainError
	if !errors.As(err, &ce) {
		return false
	}
	w.say("private path chain: %v", ce)
	fixed := 0
	for _, i := range ce.Issues {
		if !i.Fixable {
			w.say("  not fixed here: %s", i.String())
			continue
		}
		apply := w.o.yes
		if !apply {
			v, aerr := w.ask("chmod go-w "+i.Path+"? [y/N]", "")
			if aerr != nil {
				break
			}
			apply = strings.EqualFold(v, "y") || strings.EqualFold(v, "yes")
		}
		if !apply {
			w.say("  skipped: %s (still offending)", i.Path)
			continue
		}
		before, after, ferr := security.FixGoW(i.Path, w.d.uid)
		if ferr != nil {
			w.say("  not fixed: %v", ferr)
			continue
		}
		fixed++
		w.say("  fixed: %s %04o -> %04o", i.Path, before.Perm(), after.Perm())
	}
	return fixed > 0
}

// ensurePrivateDir makes dir a 0700 directory owned by uid, creating one missing level or more with mkdirPrivate;
// a symlink in the existing path, a directory that is not 0700 and a directory owned by anyone else are refused.
func ensurePrivateDir(dir string, uid int) error {
	if err := mkdirPrivate(dir); err != nil {
		return err
	}
	if _, err := privateDir(dir, uid); err != nil {
		return err
	}
	return nil
}
