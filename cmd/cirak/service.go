package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/admin"
	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// ADR-029 S3: the user service commands start, stop, status and uninstall, and
// the restart guard they share. Nothing here runs a shell, takes a unit name
// from the operator, or runs as root. Tests inject the runner and the exec.

type serviceConfig struct {
	Path          string // the config file in use ("" when only the environment is set)
	Listen        string
	Remote        bool
	ReadOnly      bool
	TokenFile     string
	TokenExpires  string
	AdminSocket   string
	OverlayDir    string
	LockDir       string
	Sessions      int
	RootAdmission bool // acl.sessions is absent/empty (ADR-029 S1): status names the root, not a count
	// ADR-029 S5 (token rotate): the effective token lifetime bound and whether the token comes from a systemd credential.
	TokenMaxLifetime string
	TokenCredential  bool
	// TokenElsewhere names the token.* keys whose effective value comes from a flag or the environment, not the
	// config file: editing the file would change nothing (flag > environment > file).
	TokenElsewhere []string
	// EnvConfigured is true when there is no config file but the environment names the daemon's own settings (the
	// H6 explicit environment): the commands then keep working as before instead of saying "no config".
	EnvConfigured bool
	Roots         []string
	OpenCodeURL   string // harness.opencode.url as resolved ("": the default); the OpenCode user line of status (ADR-038 Q6 c)
	// ADR-021 A1 S1 (init --update-claude-pin): the effective single-user Claude settings, and which of the keys
	// come from a flag or the environment (editing the file would then change nothing).
	ClaudeMode, ClaudeCommand, ClaudeVersions, ClaudeHome string
	ClaudePath                                            []string
	ClaudeElsewhere                                       []string
}

type serviceRunner interface {
	Run(ctx context.Context, name string, args ...string) error
	Output(ctx context.Context, name string, args ...string) ([]byte, error)
}

// execServiceRunner runs the commands of the service; its output goes to stdout and stderr, or to the process's own when they are nil (a caller that must keep the
// process's stdout clean, such as `worker add --json`, gives its own writers).
type execServiceRunner struct{ stdout, stderr io.Writer }

func (r execServiceRunner) Run(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if r.stdout != nil {
		cmd.Stdout = r.stdout
	}
	if r.stderr != nil {
		cmd.Stderr = r.stderr
	}
	return cmd.Run()
}

func (execServiceRunner) Output(ctx context.Context, name string, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

type serviceDeps struct {
	goos       string
	uid        int
	getenv     func(string) string
	home       func() (string, error)
	executable func() (string, error)
	stdin      io.Reader
	stdout     io.Writer
	stderr     io.Writer
	isTTY      bool
	runner     serviceRunner
	exec       func(string, []string, []string) error
	load       func(serveFlags) (serviceConfig, error)
	probe      func(context.Context, string) (int, error)
	// probeDetail is probe with the bounded list of unresolved executions whose child is gone (R4-INFLIGHT); nil: the count only
	probeDetail func(context.Context, string) (admin.Status, error)
	userName    string                  // the invoking user's account name (a system unit's name, ADR-029 D40); "" when unknown
	dial        func(addr string) error // one TCP dial of the configured listen address, for status (R2-9); nil: not asked
	// report is the ADR-032 S2 admin probe (hello, then status): the listener the running process bound. nil: not asked
	report func(ctx context.Context, socket string) (admin.Report, error)
	// procExe is the target of /proc/<pid>/exe (task #1099: which binary a unit's process runs); nil: not asked
	procExe func(pid int) (string, error)
	// procNet reads /proc/net/tcp and tcp6 for the OpenCode user line of status (ADR-038 Q6 c); nil: not asked
	procNet func(name string) ([]byte, error)
}

// rootWarning is the one line every per-user command prints when it runs as root (D40): root is a user like any
// other, with a warning, not a refusal.
const rootWarning = "running as root: this Bridge is root's own; prefer a normal user for daily use"

// warnRoot prints rootWarning once, to standard error, when uid is 0.
func warnRoot(w io.Writer, uid int) {
	if uid == 0 {
		fmt.Fprintln(w, rootWarning)
	}
}

type serviceFlags struct {
	config string
	force  bool
	purge  bool
	yes    bool
}

func parseServiceFlags(sub string, args []string, stderr io.Writer) (serviceFlags, error) {
	var f serviceFlags
	fs := flag.NewFlagSet(sub, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&f.config, "config", "", "path of the config file (the default path is used when omitted)")
	fs.BoolVar(&f.force, "force", false, "continue although an execution is in flight")
	fs.BoolVar(&f.yes, "yes", false, "do not ask for confirmation")
	if sub == "uninstall" {
		fs.BoolVar(&f.purge, "purge", false, "also remove the config, token, overlay and lock directories")
	}
	fs.Usage = func() {
		fmt.Fprintf(stderr, "usage: cirak %s [--config path] [--force] [--yes]%s\n", sub, map[bool]string{true: " [--purge]", false: ""}[sub == "uninstall"])
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return f, err
	}
	if fs.NArg() != 0 {
		return f, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	return f, nil
}

// runService is the start, stop, status and uninstall entry point. Exit codes:
// 0 success, 1 refusal or failure, 2 usage error.
func runService(sub string, args []string, d serviceDeps) int {
	f, err := parseServiceFlags(sub, args, d.stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintln(d.stderr, sub+":", err)
		return 2
	}
	cfg, err := d.load(serveFlags{config: f.config})
	if err != nil {
		fmt.Fprintln(d.stderr, sub+":", err)
		return 1
	}
	// stop and uninstall are exempt (#678 P3-5): a running service of cirak's must stay stoppable when the config
	// file is gone
	if sub != "uninstall" && sub != "stop" && noConfig(cfg.Path, f.config, cfg.EnvConfigured) {
		fmt.Fprintln(d.stderr, noConfigLine)
		return 1
	}
	// the root warning comes after the no-config check, so a root with no config sees the one line only (#678 P3-3)
	warnRoot(d.stderr, d.uid)
	s := &service{d: d, cfg: cfg}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	switch sub {
	case "start":
		err = s.start(ctx)
	case "restart":
		err = s.restart(ctx, f.force)
	case "stop":
		err = s.stop(ctx, f.force)
	case "status":
		err = s.status(ctx)
	case "uninstall":
		err = s.uninstall(ctx, f.force, f.purge, f.yes)
	default:
		err = fmt.Errorf("unknown service command %q", sub)
	}
	if err != nil {
		fmt.Fprintln(d.stderr, sub+":", err)
		return 1
	}
	return 0
}

type service struct {
	d   serviceDeps
	cfg serviceConfig
}

type serviceKind string

const (
	serviceSystemdUser   serviceKind = "systemd-user"
	serviceSystemdSystem serviceKind = "systemd-system" // root only: cirak-root.service, root has no user manager (D40)
	serviceLaunchdAgent  serviceKind = "launchd-agent"
	serviceLaunchdDaemon serviceKind = "launchd-daemon" // root only: com.nevzatcirak.cirak.root (D40)
	serviceForeground    serviceKind = "foreground"
)

// kind is the service scope of the invoking user. Every user gets their own: the user manager (systemd --user, a
// LaunchAgent); root without a user manager gets its own system unit or LaunchDaemon. A normal user never writes
// a system file: without a user manager they run in the foreground.
func (s *service) kind(ctx context.Context) serviceKind {
	switch s.d.goos {
	case "linux":
		if s.installedRootSystemUnit() {
			return serviceSystemdSystem // root already started its own system unit: stay in that scope
		}
		if _, err := s.d.runner.Output(ctx, "systemctl", "--user", "show-environment"); err == nil {
			return serviceSystemdUser
		}
		if s.d.uid == 0 {
			if _, err := s.d.runner.Output(ctx, "systemctl", "show-environment"); err == nil {
				return serviceSystemdSystem
			}
		}
		return serviceForeground
	case "darwin":
		if s.d.uid == 0 {
			return serviceLaunchdDaemon
		}
		return serviceLaunchdAgent
	default:
		return serviceForeground
	}
}

// installedRootSystemUnit reports whether root has its own marked system unit and no user unit: root's scope is then
// the system one, whatever the session offers (a user manager that exists only in some logins must not hide it).
// It reads two files and asks no service manager.
func (s *service) installedRootSystemUnit() bool {
	if s.d.uid != 0 {
		return false
	}
	sys, err := s.unitPath(serviceSystemdSystem)
	if err != nil || !markedFile(sys) {
		return false
	}
	user, err := s.userUnitPath()
	return err != nil || !markedFile(user)
}

// markedFile reports whether path is a regular file that cirak wrote (it carries a service marker).
func markedFile(path string) bool {
	data, err := os.ReadFile(path)
	return err == nil && hasServiceMarker(data)
}

func isSystemd(k serviceKind) bool { return k == serviceSystemdUser || k == serviceSystemdSystem }

func isLaunchd(k serviceKind) bool { return k == serviceLaunchdAgent || k == serviceLaunchdDaemon }

// systemctlArgs is the fixed argument list of one systemctl call in the scope of kind: --user for the user manager,
// none for root's system unit. The unit name is never an operator value.
func systemctlArgs(k serviceKind, args ...string) []string {
	if k == serviceSystemdUser {
		return append([]string{"--user"}, args...)
	}
	return args
}

// unitFileName is the name of the unit of this scope.
func (s *service) unitFileName(k serviceKind) string {
	if k == serviceSystemdSystem {
		return systemUnitName(s.d.uid, s.d.userName)
	}
	return unitName
}

func (s *service) start(ctx context.Context) error { return s.startScope(ctx, false) }

// startScope starts the service of this scope. fresh is true right after a stop (restart, connect, token rotate): the
// process is gone, so the record is rewritten. A start over a service that is already RUNNING (cirak's own unit) with
// a config that changed since the last recorded start is refused (R2-9): enable --now would leave the old config
// running. A running service with an unknown or up-to-date record keeps the old, idempotent behaviour.
func (s *service) startScope(ctx context.Context, fresh bool) error {
	k := s.kind(ctx)
	running := false
	if k != serviceForeground {
		running = !fresh && s.isRunning(ctx, k)
		if running && s.appliedState() == appliedNo {
			return errors.New(staleConfigMessage)
		}
	}
	var err error
	switch k {
	case serviceSystemdUser, serviceSystemdSystem:
		err = s.startSystemd(ctx, k)
	case serviceLaunchdAgent, serviceLaunchdDaemon:
		err = s.startLaunchd(ctx, k)
	default:
		return s.startForeground(ctx)
	}
	if err == nil && !running {
		s.recordApplied()
	}
	return err
}

// restart applies the config on disk to a running service: stop (through the restart guard) then start. A service
// that is not running is just started; a service file cirak did not write is never touched.
func (s *service) restart(ctx context.Context, force bool) error {
	k := s.kind(ctx)
	if k == serviceForeground {
		return errors.New("no user service manager: there is nothing to restart; stop the foreground Bridge and run cirak start")
	}
	if p, err := s.managedPath(k); err == nil {
		if data, rerr := os.ReadFile(p); rerr == nil && !hasServiceMarker(data) {
			return fmt.Errorf("%s was not written by cirak; leaving it in place", p)
		}
	}
	if s.isRunning(ctx, k) {
		if err := s.stop(ctx, force); err != nil {
			return err
		}
	}
	if err := s.startScope(ctx, true); err != nil {
		return err
	}
	// the other cirak user units (the console gate) keep running the old binary until they are restarted too (task #1099)
	_, err := s.restartStaleUnits(ctx, k)
	return err
}

func (s *service) startSystemd(ctx context.Context, k serviceKind) error {
	if s.cfg.Path == "" {
		return errors.New("no config file found; run cirak init first")
	}
	unit, err := s.unitPath(k)
	if err != nil {
		return err
	}
	if err := s.ensureUserUnit(unit, k); err != nil {
		return err
	}
	if err := s.run(ctx, "systemctl", systemctlArgs(k, "daemon-reload")...); err != nil {
		return err
	}
	if err := s.run(ctx, "systemctl", systemctlArgs(k, "enable", "--now", s.unitFileName(k))...); err != nil {
		return err
	}
	if k == serviceSystemdUser && !s.lingerOn(ctx) {
		fmt.Fprintln(s.d.stdout, "hint: to keep the service running after logout, run `loginctl enable-linger $USER` (a system-level setting; cirak never runs it)")
	}
	return nil
}

// unitPath is the file of the service of this scope.
func (s *service) unitPath(k serviceKind) (string, error) {
	if k == serviceSystemdSystem {
		return filepath.Join(systemUnitDir, s.unitFileName(k)), nil
	}
	return s.userUnitPath()
}

func (s *service) ensureUserUnit(path string, k serviceKind) error {
	if data, err := os.ReadFile(path); err == nil {
		if !hasServiceMarker(data) {
			return fmt.Errorf("%s exists but was not written by cirak start; leaving it in place", path)
		}
		fmt.Fprintf(s.d.stdout, "using existing user unit %s\n", path)
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	exe, err := s.d.executable()
	if err != nil {
		return err
	}
	render := renderUserUnit
	if k == serviceSystemdSystem {
		render = renderRootSystemUnit
	}
	data, err := render(userUnitOptions{Binary: exe, ConfigPath: s.cfg.Path})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("cannot create %s: %w", filepath.Dir(path), err)
	}
	if err := createExclusive(path, []byte(data), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(s.d.stdout, "wrote %s\n", path)
	return nil
}

func (s *service) userUnitPath() (string, error) {
	base := s.d.getenv("XDG_CONFIG_HOME")
	if base == "" {
		h, err := s.d.home()
		if err != nil {
			return "", err
		}
		base = filepath.Join(h, ".config")
	}
	return filepath.Join(base, "systemd", "user", unitName), nil
}

func (s *service) startLaunchd(ctx context.Context, k serviceKind) error {
	if s.cfg.Path == "" {
		return errors.New("no config file found; run cirak init first")
	}
	exe, err := s.d.executable()
	if err != nil {
		return err
	}
	h, err := s.d.home()
	if err != nil {
		return err
	}
	plist := filepath.Join(h, "Library", "LaunchAgents", agentLabel+".plist")
	label, runUser := agentLabel, ""
	if k == serviceLaunchdDaemon {
		plist, label, runUser = filepath.Join(launchDaemonDir, rootDaemonLabel+".plist"), rootDaemonLabel, "root"
	}
	if _, err := os.Lstat(plist); errors.Is(err, os.ErrNotExist) {
		logDir := filepath.Join(h, "Library", "Logs", "cirak")
		keepAlive := false // ADR-010 deployment item 4: no automatic restart of a writer service
		data, err := renderPlist(plistOptions{Label: label, Binary: exe, ConfigPath: s.cfg.Path, LogDir: logDir, UserName: runUser, WrittenBy: "cirak start", KeepAlive: &keepAlive})
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(plist), 0o755); err != nil {
			return fmt.Errorf("cannot create %s: %w", filepath.Dir(plist), err)
		}
		if err := os.MkdirAll(logDir, 0o700); err != nil {
			return fmt.Errorf("cannot create %s: %w", logDir, err)
		}
		if err := createExclusive(plist, []byte(data), 0o644); err != nil {
			return err
		}
		fmt.Fprintf(s.d.stdout, "wrote %s\n", plist)
	} else if err != nil {
		return err
	} else {
		data, err := os.ReadFile(plist)
		if err != nil {
			return err
		}
		if !hasServiceMarker(data) {
			return fmt.Errorf("%s exists but was not written by cirak start; leaving it in place", plist)
		}
	}
	return s.run(ctx, "launchctl", "bootstrap", s.launchDomain(k), plist)
}

// launchDomain is the launchd domain of the scope: the user's own GUI domain, or the system domain for root's
// own LaunchDaemon.
func (s *service) launchDomain(k serviceKind) string {
	if k == serviceLaunchdDaemon {
		return "system"
	}
	return fmt.Sprintf("gui/%d", s.d.uid)
}

func (s *service) launchTarget(k serviceKind) string {
	if k == serviceLaunchdDaemon {
		return "system/" + rootDaemonLabel
	}
	return fmt.Sprintf("gui/%d/%s", s.d.uid, agentLabel)
}

func (s *service) startForeground(context.Context) error {
	exe, err := s.d.executable()
	if err != nil {
		return err
	}
	if s.cfg.AdminSocket != "" {
		// the runtime directory of a user without a user manager may be gone: make the socket directory (0700,
		// owned by this process) so the admin socket and the restart guard work (R2-7)
		if err := ensurePrivateDir(filepath.Dir(s.cfg.AdminSocket), os.Geteuid()); err != nil {
			return fmt.Errorf("the admin socket directory: %w", err)
		}
	}
	fmt.Fprintln(s.d.stdout, "no systemd user manager: running the Bridge in the foreground (Ctrl-C to stop)")
	env := os.Environ()
	if s.cfg.Path != "" {
		env = setEnv(env, "CIRAK_CONFIG", s.cfg.Path)
	}
	return s.d.exec(exe, []string{exe, "serve"}, env)
}

func setEnv(env []string, key, value string) []string {
	out := make([]string, 0, len(env)+1)
	for _, e := range env {
		if !strings.HasPrefix(e, key+"=") {
			out = append(out, e)
		}
	}
	return append(out, key+"="+value)
}

func (s *service) stop(ctx context.Context, force bool) error {
	k := s.kind(ctx)
	if p, ok := s.notOurs(k); ok {
		fmt.Fprintf(s.d.stdout, "%s\n", p)
		return nil
	}
	switch {
	case isSystemd(k):
		active, err := s.systemdActive(ctx, k)
		if err != nil {
			return err
		}
		if !active {
			fmt.Fprintf(s.d.stdout, "cirak is not running (%s)\n", systemdLabel(k))
			return nil
		}
		if err := s.guard(ctx, force); err != nil {
			return err
		}
		s.recordStopRequest(time.Now()) // so that the Bridge that comes back can say who asked (task #1702)
		err = s.run(ctx, "systemctl", systemctlArgs(k, "stop", s.unitFileName(k))...)
		if err != nil {
			s.withdrawStopRequest() // a stop that failed stopped nothing: the request is not the cause of a later stop
		}
		return err
	case isLaunchd(k):
		if _, err := s.d.runner.Output(ctx, "launchctl", "print", s.launchTarget(k)); err != nil {
			fmt.Fprintln(s.d.stdout, "cirak is not running (launchd)")
			return nil
		}
		if err := s.guard(ctx, force); err != nil {
			return err
		}
		return s.run(ctx, "launchctl", "bootout", s.launchTarget(k))
	default:
		fmt.Fprintln(s.d.stdout, "cirak is not running as a user service")
		return nil
	}
}

// systemdLabel names the scope in a message: the user manager, or root's system manager.
func systemdLabel(k serviceKind) string {
	if k == serviceSystemdUser {
		return "systemd --user"
	}
	return "systemd"
}

func (s *service) systemdActive(ctx context.Context, k serviceKind) (bool, error) {
	out, err := s.d.runner.Output(ctx, "systemctl", systemctlArgs(k, "is-active", s.unitFileName(k))...)
	state := strings.TrimSpace(string(out))
	if err != nil {
		switch state {
		case "inactive", "failed", "unknown":
			return false, nil
		}
		return false, fmt.Errorf("systemctl is-active: %w", err)
	}
	return state == "active", nil
}

// guard is the restart guard of ADR-029 S3: an execution in flight, or an
// answer that cannot be obtained, refuses the stop. --force is the explicit
// operator override.
func (s *service) guard(ctx context.Context, force bool) error {
	if force {
		return nil
	}
	if s.cfg.AdminSocket == "" {
		return errors.New("cannot determine whether an execution is in flight: writer.admin_socket is not configured; use --force")
	}
	st, err := s.inflight(ctx)
	n := st.InFlight
	if err != nil {
		// R3-LIVE (#809 R3-1): after an upgrade the RUNNING process is older than the admin socket, so the socket file the config names
		// does not exist: say that plainly instead of an opaque connection error
		if _, serr := os.Lstat(s.cfg.AdminSocket); errors.Is(serr, fs.ErrNotExist) {
			return errors.New("cannot determine whether an execution is in flight: the running process predates the admin socket (writer.admin_socket is configured but no socket exists, so the process was started before it was), and no in-flight check is possible; rerun with --force")
		}
		return fmt.Errorf("cannot determine whether an execution is in flight: %w; use --force", err)
	}
	if n > 0 {
		msg := fmt.Sprintf("%d execution(s) in flight; use --force to stop anyway", n)
		if h := inFlightLines(st); h != "" {
			msg += h
		}
		if h := unresolvedHelp(st, s.cfg.AdminSocket); h != "" {
			msg += "\n" + h
		}
		return errors.New(msg)
	}
	return nil
}

// inflight asks the admin socket: the count and, from a server that has it, the executions whose child is gone.
func (s *service) inflight(ctx context.Context) (admin.Status, error) {
	if s.d.probeDetail != nil {
		return s.d.probeDetail(ctx, s.cfg.AdminSocket)
	}
	n, err := s.d.probe(ctx, s.cfg.AdminSocket)
	return admin.Status{InFlight: n}, err
}

var (
	unresolvedSessionPattern   = regexp.MustCompile(`^claudecode:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	unresolvedExecutionPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)
	inFlightOpenCodePattern    = regexp.MustCompile(`^opencode:ses[A-Za-z0-9_-]{1,253}$`)
	inFlightStartedPattern     = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$`)
)

// maxUnresolvedPrinted bounds what the client prints, whatever the server sent.
const maxUnresolvedPrinted = 10

// validUnresolved keeps only the entries whose ids have the closed forms (`claudecode:<uuid>`, a 32-hex execution id), at most
// maxUnresolvedPrinted: a socket peer's text is never printed unvalidated (R836-FIX-1, #845 P3-2, #846 P3-1).
func validUnresolved(in []execution.UnresolvedRun) []execution.UnresolvedRun {
	var out []execution.UnresolvedRun
	for _, u := range in {
		if len(out) == maxUnresolvedPrinted {
			break
		}
		if unresolvedSessionPattern.MatchString(u.SessionID) && unresolvedExecutionPattern.MatchString(u.ExecutionID) {
			out = append(out, u)
		}
	}
	return out
}

// validInFlightRuns keeps only the runs whose session, execution, start time and closed word have the closed forms, at most
// maxUnresolvedPrinted: a socket peer's text is never printed unvalidated.
func validInFlightRuns(in []execution.InFlightRun) []execution.InFlightRun {
	var out []execution.InFlightRun
	for _, u := range in {
		if len(out) == maxUnresolvedPrinted {
			break
		}
		if !unresolvedSessionPattern.MatchString(u.SessionID) && !inFlightOpenCodePattern.MatchString(u.SessionID) {
			continue
		}
		if !unresolvedExecutionPattern.MatchString(u.ExecutionID) || !inFlightStartedPattern.MatchString(u.Started) {
			continue
		}
		if _, err := time.Parse(time.RFC3339, u.Started); err != nil {
			continue
		}
		if u.State != execution.InFlightWorking && u.State != execution.InFlightNoAnswer {
			continue
		}
		out = append(out, u)
	}
	return out
}

// inFlightLines names the bounded in-flight runs in plain words, validated; it adds what to do when every counted run is no_answer,
// or what --force really does when one works. Empty when the server sent no list (an older server) or none is valid.
func inFlightLines(st admin.Status) string {
	if st.InFlightRuns == nil {
		return ""
	}
	list := validInFlightRuns(st.InFlightRuns)
	var b strings.Builder
	working := 0
	hasOpenCodeNoAnswer := false
	for _, r := range list {
		if r.State == execution.InFlightNoAnswer {
			if strings.HasPrefix(r.SessionID, "opencode:") {
				hasOpenCodeNoAnswer = true
				fmt.Fprintf(&b, "\n  %s (execution %s): started %s; no answer now, and its harness says it is idle", r.SessionID, r.ExecutionID, r.Started)
			} else {
				fmt.Fprintf(&b, "\n  %s (execution %s): started %s; its program has ended and its result is not known", r.SessionID, r.ExecutionID, r.Started)
			}
		} else {
			working++
			fmt.Fprintf(&b, "\n  %s (execution %s): started %s; working", r.SessionID, r.ExecutionID, r.Started)
		}
	}
	if n := st.InFlight - len(list); n > 0 {
		fmt.Fprintf(&b, "\n  and %d more, not listed", n)
	}
	if working == 0 && len(list) == st.InFlight {
		if hasOpenCodeNoAnswer {
			b.WriteString("\nNo run is working: close the OpenCode run with interrupt_execution in Chat (use its execution id), or go on with --force; nothing that works is lost.")
		} else {
			b.WriteString("\nNo run is working: go on with --force; nothing that works is lost.")
		}
	} else if working > 0 {
		b.WriteString("\n--force ends the Bridge's watching of a working run: an OpenCode run is not aborted and may go on in its session, and the Bridge does not watch it again; a Claude Code run on this host is sent SIGINT and then SIGTERM, and what is left of it ends with the service, so what it was doing is lost.")
	}
	return b.String()
}

// socketArg is " --socket <path>" for a configured admin socket whose path needs no shell quoting, else "" (the command then resolves the socket itself).
func socketArg(p string) string {
	if p == "" || strings.Trim(p, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_./-") != "" {
		return ""
	}
	return " --socket " + p
}

// unresolvedHelp says what the unresolved-with-child-gone executions are and how the operator clears them: it prints only
// validated ids. The guard of such a session stays held and only the operator releases it (ADR-021 D14 Q3); once released, the run
// no longer counts in flight and the restart proceeds. The list is a snapshot as of the child's exit; the release re-checks live.
func unresolvedHelp(st admin.Status, socket string) string {
	list := validUnresolved(st.Unresolved)
	if len(list) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d of them ended with an unresolved identity and, as of the child's exit, nothing of them is running (process group empty), but the session guard is held. Release it as the operator (TICKET is a label you choose: letters, digits, dot, dash, underscore, up to 64), then run the restart again:", len(list))
	for _, u := range list {
		fmt.Fprintf(&b, "\n  cirak admin release-guard --session %s --execution %s --ticket TICKET%s", u.SessionID, u.ExecutionID, socketArg(socket))
	}
	b.WriteString("\n(the release re-checks live that the child exited and its process group is empty; or use --force: the restart then drops the in-memory guard without that check)")
	return b.String()
}

func (s *service) status(ctx context.Context) error {
	path := s.cfg.Path
	if path == "" {
		path = "(environment only)"
	}
	mode := "local"
	if s.cfg.Remote {
		mode = "remote"
	}
	if s.cfg.ReadOnly {
		mode += ", read-only"
	}
	fmt.Fprintf(s.d.stdout, "config: %s\n", path)
	fmt.Fprintf(s.d.stdout, "listen: %s\n", s.cfg.Listen)
	fmt.Fprintf(s.d.stdout, "mode: %s\n", mode)
	fmt.Fprintf(s.d.stdout, "token expiry: %s\n", valueOr(s.cfg.TokenExpires, "unknown"))
	if s.cfg.RootAdmission {
		roots := strings.Join(s.cfg.Roots, ", ")
		if roots == "" {
			roots = "no root configured"
		}
		fmt.Fprintf(s.d.stdout, "sessions: root admission (%s)\n", roots)
	} else {
		fmt.Fprintf(s.d.stdout, "sessions: %d\n", s.cfg.Sessions)
	}
	running := s.runningLine(ctx)
	fmt.Fprintln(s.d.stdout, running)
	if strings.HasPrefix(running, "running: no") {
		s.printStopReason(ctx) // task #1491: why it is stopped, from what the user manager says (read-only)
	}
	if strings.HasPrefix(running, "running: yes") {
		for _, l := range s.applyLines(ctx) {
			fmt.Fprintln(s.d.stdout, l)
		}
	}
	if s.cfg.AdminSocket == "" {
		fmt.Fprintln(s.d.stdout, "in-flight: unknown (writer.admin_socket is not configured)")
	} else if st, err := s.inflight(ctx); err != nil {
		fmt.Fprintf(s.d.stdout, "in-flight: unknown (%v)\n", err)
	} else {
		fmt.Fprintf(s.d.stdout, "in-flight: %d\n", st.InFlight)
		if h := unresolvedHelp(st, s.cfg.AdminSocket); h != "" {
			fmt.Fprintf(s.d.stdout, "unresolved (child exited): %d of the in-flight executions\n%s\n", len(validUnresolved(st.Unresolved)), h)
		}
	}
	s.unitLines(ctx)
	if l := s.consoleLine(ctx); l != "" { // CONSOLE-STAYS (#3126)
		fmt.Fprintln(s.d.stdout, l)
	}
	s.openCodeUserLine()
	fmt.Fprintln(s.d.stdout, "doctor: run `cirak doctor` for the full check")
	return nil
}

func valueOr(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func (s *service) uninstall(ctx context.Context, force, purge, yes bool) error {
	unit, err := s.serviceFile()
	if err != nil {
		return err
	}
	ours := false
	if unit != "" {
		if data, err := os.ReadFile(unit); err == nil && hasServiceMarker(data) {
			ours = true
		}
	}
	if !ours && unit != "" {
		fmt.Fprintf(s.d.stdout, "service file %s was not written by cirak; leaving it in place\n", unit)
	}
	var targets []purgeTarget
	if ours {
		targets = append(targets, purgeTarget{path: unit, kind: "unit"})
	}
	var notes []string
	if purge {
		var extra []purgeTarget
		extra, notes = s.purgeTargets()
		targets = append(targets, extra...)
	}
	if len(targets) == 0 {
		for _, n := range notes {
			fmt.Fprintln(s.d.stdout, n)
		}
		fmt.Fprintln(s.d.stdout, "nothing to remove")
		return nil
	}
	fmt.Fprintln(s.d.stdout, "will remove:")
	for _, t := range targets {
		fmt.Fprintf(s.d.stdout, "  %s\n", t.path)
	}
	for _, n := range notes {
		fmt.Fprintln(s.d.stdout, n)
	}
	if purge {
		// ADR-029: a purge is a typed yes, never --yes and never a plain y.
		if !s.d.isTTY {
			return errors.New("--purge needs a typed yes on a terminal; nothing was removed")
		}
		fmt.Fprint(s.d.stdout, "Type yes to remove these files: ")
		line, err := bufio.NewReader(s.d.stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if strings.TrimSpace(line) != "yes" {
			fmt.Fprintln(s.d.stdout, "nothing removed")
			return nil
		}
	} else if !yes {
		if !s.d.isTTY {
			return errors.New("refusing to remove files without confirmation; pass --yes")
		}
		fmt.Fprint(s.d.stdout, "Remove these files? [y/N] ")
		line, err := bufio.NewReader(s.d.stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		answer := strings.ToLower(strings.TrimSpace(line))
		if answer != "y" && answer != "yes" {
			fmt.Fprintln(s.d.stdout, "nothing removed")
			return nil
		}
	}
	// Stop only after the operator has confirmed the removal, so a declined uninstall leaves the service
	// running; the restart guard still runs before anything is stopped.
	if ours {
		if err := s.stopForUninstall(ctx, force); err != nil {
			return err
		}
	}
	for _, t := range targets {
		if !s.stillSafe(t) {
			fmt.Fprintf(s.d.stdout, "left in place: %s (it changed after the check; nothing was removed)\n", t.path)
			continue
		}
		if err := removePurgeTarget(t); err != nil {
			return err
		}
		fmt.Fprintf(s.d.stdout, "removed %s\n", t.path)
	}
	if k := s.kind(ctx); ours && s.d.goos == "linux" && isSystemd(k) {
		if err := s.run(ctx, "systemctl", systemctlArgs(k, "daemon-reload")...); err != nil {
			return err
		}
	}
	return nil
}

func (s *service) serviceFile() (string, error) {
	switch s.d.goos {
	case "linux":
		// no service manager is asked before the operator has confirmed: the file is decided by what is on disk
		if s.installedRootSystemUnit() {
			return s.unitPath(serviceSystemdSystem)
		}
		return s.userUnitPath()
	case "darwin":
		if s.d.uid == 0 {
			return filepath.Join(launchDaemonDir, rootDaemonLabel+".plist"), nil
		}
		h, err := s.d.home()
		if err != nil {
			return "", err
		}
		return filepath.Join(h, "Library", "LaunchAgents", agentLabel+".plist"), nil
	default:
		return "", nil
	}
}

func (s *service) stopForUninstall(ctx context.Context, force bool) error {
	switch k := s.kind(ctx); {
	case isSystemd(k):
		active, err := s.systemdActive(ctx, k)
		if err != nil {
			return err
		}
		if active {
			if err := s.guard(ctx, force); err != nil {
				return err
			}
			s.recordStopRequest(time.Now())
			err := s.run(ctx, "systemctl", systemctlArgs(k, "disable", "--now", s.unitFileName(k))...)
			if err != nil {
				s.withdrawStopRequest()
			}
			return err
		}
		// An enabled-but-inactive unit still has a wants link; disable it (without --now).
		return s.run(ctx, "systemctl", systemctlArgs(k, "disable", s.unitFileName(k))...)
	case isLaunchd(k):
		if _, err := s.d.runner.Output(ctx, "launchctl", "print", s.launchTarget(k)); err != nil {
			return nil
		}
		if err := s.guard(ctx, force); err != nil {
			return err
		}
		return s.run(ctx, "launchctl", "bootout", s.launchTarget(k))
	default:
		return nil
	}
}

func (s *service) run(ctx context.Context, name string, args ...string) error {
	fmt.Fprintf(s.d.stdout, "+ %s %s\n", name, strings.Join(args, " "))
	return s.d.runner.Run(ctx, name, args...)
}

// productionServiceDeps wires the process: the environment after the ADR-026
// conflict rule, the real home and executable, the system runner and the admin
// status probe. Tests replace every one of them.
func productionServiceDeps(getenv func(string) string) serviceDeps {
	d := serviceDeps{
		goos: runtime.GOOS, uid: os.Geteuid(), getenv: getenv, home: os.UserHomeDir,
		executable: os.Executable, stdin: os.Stdin, stdout: os.Stdout, stderr: os.Stderr,
		isTTY: stdinIsTerminalPortable(), runner: execServiceRunner{}, exec: serviceExec,
		probe: admin.CallStatus, probeDetail: admin.CallStatusDetail, report: admin.Probe, procExe: procExeLink, procNet: prodProcNet, userName: currentUserName(), dial: func(addr string) error { return dialRetry(addr, 3*time.Second, 250*time.Millisecond) },
	}
	d.load = func(f serveFlags) (serviceConfig, error) {
		l, err := loadEffective(f, d.getenv, uint32(d.uid), d.home)
		if err != nil {
			return serviceConfig{}, err
		}
		g := l.res.Get
		cfg := serviceConfig{
			Path: l.path, Listen: g("CIRAK_LISTEN"), Remote: g("CIRAK_PUBLIC_ORIGIN") != "",
			ReadOnly: g("CIRAK_READ_ONLY") == "1", TokenFile: g("CIRAK_TOKEN_FILE"),
			TokenExpires: g("CIRAK_TOKEN_EXPIRES"), AdminSocket: g("CIRAK_ADMIN_SOCKET"),
			OverlayDir: g("CIRAK_OVERLAY_DIR"), LockDir: g("CIRAK_WRITER_LOCK_DIR"),
		}
		if cfg.Listen == "" {
			cfg.Listen = "127.0.0.1:8080"
		}
		cfg.EnvConfigured = envExplicit(g)
		cfg.TokenMaxLifetime = g("CIRAK_TOKEN_MAX_LIFETIME")
		cfg.TokenCredential = g("CIRAK_TOKEN_CREDENTIAL") != ""
		for _, k := range []string{"token.file", "token.expires"} {
			if src := l.res.Source[k]; src == config.FromFlag || src == config.FromEnv {
				cfg.TokenElsewhere = append(cfg.TokenElsewhere, k)
			}
		}
		cfg.OpenCodeURL = g("OPENCODE_URL")
		cfg.ClaudeMode, cfg.ClaudeCommand, cfg.ClaudeVersions, cfg.ClaudeHome = g("CIRAK_CLAUDE_MODE"), g("CIRAK_CLAUDE_COMMAND"), g("CIRAK_CLAUDE_VERSIONS"), g("CIRAK_CLAUDE_HOME")
		cfg.ClaudePath = splitList(g("CIRAK_CLAUDE_PATH"), string(os.PathListSeparator))
		for _, k := range []string{"harness.claude.mode", "harness.claude.command", "harness.claude.versions"} {
			if src := l.res.Source[k]; src == config.FromFlag || src == config.FromEnv {
				cfg.ClaudeElsewhere = append(cfg.ClaudeElsewhere, k)
			}
		}
		raw := g("CIRAK_ALLOWED_SESSIONS")
		cfg.RootAdmission = raw == ""
		cfg.Roots = splitList(g("CIRAK_ALLOWED_ROOTS"), string(os.PathListSeparator))
		for _, id := range strings.Split(raw, ",") {
			if strings.TrimSpace(id) != "" {
				cfg.Sessions++
			}
		}
		return cfg, nil
	}
	return d
}

// stdinIsTerminalPortable is a character-device test, so the uninstall prompt
// also works outside Linux (the existing stdinIsTerminal is Linux-only).
func stdinIsTerminalPortable() bool {
	fi, err := os.Stdin.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// noConfigLine is the one line every per-user command prints when there is nothing to work with (rc.2 "noise"
// finding): instead of env-only defaults.
const noConfigLine = "no config: run cirak init"

// noConfig reports whether a command has no configuration: no config file, no explicit --config, and no explicit
// environment (the H6 explicit environment keeps working as before).
func noConfig(path, flagPath string, envConfigured bool) bool {
	return path == "" && flagPath == "" && !envConfigured
}

// envExplicit reports whether the environment names the daemon's own settings (the allowed roots or a token source),
// under the CIRAK_ or the legacy prefix.
func envExplicit(get func(string) string) bool {
	for _, n := range []string{"ALLOWED_ROOTS", "TOKEN_FILE", "TOKEN", "TOKEN_CREDENTIAL"} {
		if get(envPrefix+n) != "" || get(legacyPrefix+n) != "" {
			return true
		}
	}
	return false
}

// lingerOn reports whether systemd keeps this user's services after logout (R2-8): `loginctl show-user <uid> -p
// Linger` with a fixed argument list and a short timeout; any failure or any other answer is "not known on", so the
// hint is printed as before.
func (s *service) lingerOn(ctx context.Context) bool {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := s.d.runner.Output(cctx, "loginctl", "show-user", strconv.Itoa(s.d.uid), "-p", "Linger")
	return err == nil && strings.TrimSpace(string(out)) == "Linger=yes"
}

// currentUserName is the invoking user's account name, "" when the account database cannot say.
func currentUserName() string {
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return ""
}

// managedPath is the service file of the scope: the file whose marker says whether cirak wrote the service.
func (s *service) managedPath(k serviceKind) (string, error) {
	switch k {
	case serviceSystemdUser, serviceSystemdSystem:
		return s.unitPath(k)
	case serviceLaunchdAgent:
		h, err := s.d.home()
		if err != nil {
			return "", err
		}
		return filepath.Join(h, "Library", "LaunchAgents", agentLabel+".plist"), nil
	case serviceLaunchdDaemon:
		return filepath.Join(launchDaemonDir, rootDaemonLabel+".plist"), nil
	}
	return "", errors.New("no service file in this scope")
}

// notOurs says, before ANY command is issued about a service of this scope, that it is not cirak's: the service
// file is absent, or it does not carry the marker the renderers write (R672-FIX-1, #674 F1). A unit of the same
// name that somebody else wrote is never probed, stopped or reported as cirak's. The foreground has no file.
func (s *service) notOurs(k serviceKind) (string, bool) {
	if k == serviceForeground {
		return "", false
	}
	p, err := s.managedPath(k)
	if err != nil {
		return "cirak is not running (" + err.Error() + ")", true
	}
	data, err := os.ReadFile(p)
	switch {
	case err == nil && hasServiceMarker(data):
		return "", false
	case err == nil:
		return p + " was not written by cirak; leaving it in place", true
	case !errors.Is(err, os.ErrNotExist):
		// an unreadable file (EACCES, a directory) is not an absent one: say so, and still touch nothing (#686 P3-3)
		return "cirak is not running (the service file at " + p + " could not be read: " + unwrapErr(err).Error() + "; leaving it in place)", true
	}
	return "cirak is not running (no service file at " + p + ")", true
}

// runningLine is the status line about the service of this scope.
func (s *service) runningLine(ctx context.Context) string {
	k := s.kind(ctx)
	if msg, ok := s.notOurs(k); ok {
		return "running: no (" + msg + ")"
	}
	switch {
	case isSystemd(k):
		active, err := s.systemdActive(ctx, k)
		switch {
		case err != nil:
			return fmt.Sprintf("running: unknown (%v)", err)
		case active:
			return fmt.Sprintf("running: yes (%s)", systemdLabel(k))
		}
		return "running: no"
	case isLaunchd(k):
		if _, err := s.d.runner.Output(ctx, "launchctl", "print", s.launchTarget(k)); err != nil {
			return "running: no (launchd)"
		}
		return "running: yes (launchd)"
	}
	return "running: no user manager (foreground only)"
}
