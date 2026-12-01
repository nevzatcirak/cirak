package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/admin"
	"github.com/nevzatcirak/cirak/internal/config"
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
}

type serviceRunner interface {
	Run(ctx context.Context, name string, args ...string) error
	Output(ctx context.Context, name string, args ...string) ([]byte, error)
}

type execServiceRunner struct{}

func (execServiceRunner) Run(ctx context.Context, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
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
	if sub != "status" && d.uid == 0 {
		fmt.Fprintln(d.stderr, sub+": refusing to run as root; a system unit stays the init --install-service path")
		return 1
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
	s := &service{d: d, cfg: cfg}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	switch sub {
	case "start":
		err = s.start(ctx)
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
	serviceSystemdUser  serviceKind = "systemd-user"
	serviceLaunchdAgent serviceKind = "launchd-agent"
	serviceForeground   serviceKind = "foreground"
)

func (s *service) kind(ctx context.Context) serviceKind {
	switch s.d.goos {
	case "linux":
		if _, err := s.d.runner.Output(ctx, "systemctl", "--user", "show-environment"); err == nil {
			return serviceSystemdUser
		}
		return serviceForeground
	case "darwin":
		return serviceLaunchdAgent
	default:
		return serviceForeground
	}
}

func (s *service) start(ctx context.Context) error {
	switch s.kind(ctx) {
	case serviceSystemdUser:
		return s.startSystemd(ctx)
	case serviceLaunchdAgent:
		return s.startLaunchd(ctx)
	default:
		return s.startForeground(ctx)
	}
}

func (s *service) startSystemd(ctx context.Context) error {
	if s.cfg.Path == "" {
		return errors.New("no config file found; run cirak init first")
	}
	unit, err := s.userUnitPath()
	if err != nil {
		return err
	}
	if err := s.ensureUserUnit(unit); err != nil {
		return err
	}
	if err := s.run(ctx, "systemctl", "--user", "daemon-reload"); err != nil {
		return err
	}
	if err := s.run(ctx, "systemctl", "--user", "enable", "--now", unitName); err != nil {
		return err
	}
	if !s.lingerOn(ctx) {
		fmt.Fprintln(s.d.stdout, "hint: to keep the service running after logout, run `loginctl enable-linger $USER` (a system-level setting; cirak never runs it)")
	}
	return nil
}

func (s *service) ensureUserUnit(path string) error {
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
	data, err := renderUserUnit(userUnitOptions{Binary: exe, ConfigPath: s.cfg.Path})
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

func (s *service) startLaunchd(ctx context.Context) error {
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
	if _, err := os.Lstat(plist); errors.Is(err, os.ErrNotExist) {
		logDir := filepath.Join(h, "Library", "Logs", "cirak")
		keepAlive := false // ADR-010 deployment item 4: no automatic restart of a writer service
		data, err := renderPlist(plistOptions{Label: agentLabel, Binary: exe, ConfigPath: s.cfg.Path, LogDir: logDir, WrittenBy: "cirak start", KeepAlive: &keepAlive})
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
	return s.run(ctx, "launchctl", "bootstrap", s.launchDomain(), plist)
}

func (s *service) launchDomain() string { return fmt.Sprintf("gui/%d", s.d.uid) }

func (s *service) launchTarget() string {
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
	switch s.kind(ctx) {
	case serviceSystemdUser:
		active, err := s.systemdActive(ctx)
		if err != nil {
			return err
		}
		if !active {
			fmt.Fprintln(s.d.stdout, "cirak is not running (systemd --user)")
			return nil
		}
		if err := s.guard(ctx, force); err != nil {
			return err
		}
		return s.run(ctx, "systemctl", "--user", "stop", unitName)
	case serviceLaunchdAgent:
		if _, err := s.d.runner.Output(ctx, "launchctl", "print", s.launchTarget()); err != nil {
			fmt.Fprintln(s.d.stdout, "cirak is not running (launchd)")
			return nil
		}
		if err := s.guard(ctx, force); err != nil {
			return err
		}
		return s.run(ctx, "launchctl", "bootout", s.launchTarget())
	default:
		fmt.Fprintln(s.d.stdout, "cirak is not running as a user service")
		return nil
	}
}

func (s *service) systemdActive(ctx context.Context) (bool, error) {
	out, err := s.d.runner.Output(ctx, "systemctl", "--user", "is-active", unitName)
	state := strings.TrimSpace(string(out))
	if err != nil {
		switch state {
		case "inactive", "failed", "unknown":
			return false, nil
		}
		return false, fmt.Errorf("systemctl --user is-active: %w", err)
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
	n, err := s.d.probe(ctx, s.cfg.AdminSocket)
	if err != nil {
		return fmt.Errorf("cannot determine whether an execution is in flight: %w; use --force", err)
	}
	if n > 0 {
		return fmt.Errorf("%d execution(s) in flight; use --force to stop anyway", n)
	}
	return nil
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
	switch s.kind(ctx) {
	case serviceSystemdUser:
		active, err := s.systemdActive(ctx)
		switch {
		case err != nil:
			fmt.Fprintf(s.d.stdout, "running: unknown (%v)\n", err)
		case active:
			fmt.Fprintln(s.d.stdout, "running: yes (systemd --user)")
		default:
			fmt.Fprintln(s.d.stdout, "running: no")
		}
	case serviceLaunchdAgent:
		if _, err := s.d.runner.Output(ctx, "launchctl", "print", s.launchTarget()); err != nil {
			fmt.Fprintln(s.d.stdout, "running: no (launchd)")
		} else {
			fmt.Fprintln(s.d.stdout, "running: yes (launchd)")
		}
	default:
		fmt.Fprintln(s.d.stdout, "running: no user manager (foreground only)")
	}
	if s.cfg.AdminSocket == "" {
		fmt.Fprintln(s.d.stdout, "in-flight: unknown (writer.admin_socket is not configured)")
	} else if n, err := s.d.probe(ctx, s.cfg.AdminSocket); err != nil {
		fmt.Fprintf(s.d.stdout, "in-flight: unknown (%v)\n", err)
	} else {
		fmt.Fprintf(s.d.stdout, "in-flight: %d\n", n)
	}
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
	if ours && s.d.goos == "linux" && s.kind(ctx) == serviceSystemdUser {
		if err := s.run(ctx, "systemctl", "--user", "daemon-reload"); err != nil {
			return err
		}
	}
	return nil
}

func (s *service) serviceFile() (string, error) {
	switch s.d.goos {
	case "linux":
		return s.userUnitPath()
	case "darwin":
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
	switch s.kind(ctx) {
	case serviceSystemdUser:
		active, err := s.systemdActive(ctx)
		if err != nil {
			return err
		}
		if active {
			if err := s.guard(ctx, force); err != nil {
				return err
			}
			return s.run(ctx, "systemctl", "--user", "disable", "--now", unitName)
		}
		// An enabled-but-inactive unit still has a default.target.wants link; disable it (without --now).
		return s.run(ctx, "systemctl", "--user", "disable", unitName)
	case serviceLaunchdAgent:
		if _, err := s.d.runner.Output(ctx, "launchctl", "print", s.launchTarget()); err != nil {
			return nil
		}
		if err := s.guard(ctx, force); err != nil {
			return err
		}
		return s.run(ctx, "launchctl", "bootout", s.launchTarget())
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
		probe: admin.CallStatus,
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
