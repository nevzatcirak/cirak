package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/config"
)

// ADR-027 section 1.2: flag, then environment, then the config file, then the default. This file wires the
// internal/config package to the process: the flags of the daemon, the discovery of the file, and the one
// function (loadEffective) that main and `cirak config check` share, so a configuration that checks clean is
// the one that starts.

// systemConfigPath is a variable only so that tests can point discovery at a temp directory.
var systemConfigPath = "/etc/cirak/config.json"

// serveFlags are the flags of the daemon. Only settings with a real operational need have one; every other
// value comes from the environment or the file.
type serveFlags struct {
	config    string
	listen    string
	readOnly  bool
	tokenFile string
}

const precedenceHelp = `Precedence per setting: flag, then environment (CIRAK_*, plus the legacy names of the compatibility
window), then the config file, then the default. The config file is --config, else $CIRAK_CONFIG, else the first
existing of /etc/cirak/config.json and $XDG_CONFIG_HOME/cirak/config.json (~/.config/cirak/config.json); no file
in the current directory is ever read. With no file the daemon reads the environment exactly as before.`

func newFlagSet(name string, stderr io.Writer) (*flag.FlagSet, *serveFlags) {
	f := &serveFlags{}
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&f.config, "config", "", "path of the config file (it must exist)")
	fs.StringVar(&f.listen, "listen", "", "listen address (server.listen; loopback unless remote mode)")
	fs.BoolVar(&f.readOnly, "read-only", false, "read-only ingress (server.read_only)")
	fs.StringVar(&f.tokenFile, "token-file", "", "absolute path of the token file (token.file); never the token itself")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "usage: %s [serve] [--config path] [--listen addr] [--read-only] [--token-file path]\n\n%s\n", name, precedenceHelp)
		fs.PrintDefaults()
	}
	return fs, f
}

// parseServeFlags parses the daemon arguments. The word "serve" is accepted and optional (a unit may spell
// it); any other positional argument is a usage error.
func parseServeFlags(args []string, stderr io.Writer) (serveFlags, error) {
	if len(args) > 0 && args[0] == "serve" {
		args = args[1:]
	}
	fs, f := newFlagSet("cirak", stderr)
	if err := fs.Parse(args); err != nil {
		return serveFlags{}, err
	}
	if fs.NArg() != 0 {
		fs.Usage()
		return serveFlags{}, errors.New("unexpected argument " + fs.Arg(0))
	}
	return *f, nil
}

// asMap is the flags as key paths in the environment form; only a flag that was given is present.
func (f serveFlags) asMap() map[string]string {
	m := map[string]string{}
	if f.listen != "" {
		m["server.listen"] = f.listen
	}
	if f.readOnly {
		m["server.read_only"] = "1"
	}
	if f.tokenFile != "" {
		m["token.file"] = f.tokenFile
	}
	return m
}

// locateConfig returns the config file in use and whether it was asked for. An asked-for file (--config,
// then CIRAK_CONFIG) must exist; otherwise the first existing of the system file and the per-user file wins;
// none means environment only. No relative path and no file in the current directory is ever considered.
func locateConfig(flagPath string, env func(string) string, home func() (string, error)) (path string, explicit bool, err error) {
	path, explicit, _, err = locateConfigFull(flagPath, env, home)
	return path, explicit, err
}

// locateConfigFull is locateConfig that also returns the discovered candidates that were passed over (H6-FIX-1).
// An explicit file stays strict: any probe error is fatal. A discovered candidate that cannot hold a file is
// skipped with a note (config.Discover): ENOTDIR for either, and EACCES/EPERM for the per-user candidate, whose
// home a unit's ProtectHome makes inaccessible. The system file is not skipped on EACCES, because it may exist
// and configure the start (fail closed). A file that is there but breaks the file rules is refused by Load, not
// skipped. The per-user candidate is not dropped by a guess about the service (no HOME, HOME outside an allowed
// area): the probe decides, so a per-user file a service can really read is still found and still warned about.
func locateConfigFull(flagPath string, env func(string) string, home func() (string, error)) (path string, explicit bool, skipped []config.Skip, err error) {
	switch {
	case flagPath != "":
		path, explicit = flagPath, true
	case env(config.EnvConfig) != "":
		path, explicit = env(config.EnvConfig), true
	}
	if explicit {
		if !filepath.IsAbs(path) {
			return "", true, nil, fmt.Errorf("the config path %q must be absolute", path)
		}
		ok, err := config.ExistsWith(path, lstatFn)
		if err != nil {
			return "", true, nil, err
		}
		if !ok {
			return "", true, nil, fmt.Errorf("config file %s does not exist", path)
		}
		return path, true, nil, nil
	}
	type cand struct {
		path    string
		perUser bool
	}
	candidates := []cand{{systemConfigPath, false}}
	if x := env("XDG_CONFIG_HOME"); x != "" {
		candidates = append(candidates, cand{filepath.Join(x, "cirak", "config.json"), true})
	} else if h, herr := home(); herr == nil && h != "" {
		candidates = append(candidates, cand{filepath.Join(h, ".config", "cirak", "config.json"), true})
	}
	for _, c := range candidates {
		if !filepath.IsAbs(c.path) {
			continue
		}
		ok, skip, err := config.Discover(c.path, c.perUser, lstatFn)
		if err != nil {
			return "", false, skipped, err
		}
		if skip != nil {
			skipped = append(skipped, *skip)
		}
		if ok {
			return c.path, false, skipped, nil
		}
	}
	return "", false, skipped, nil
}

// loaded is the effective configuration of one start or one check.
type loaded struct {
	res      *config.Result
	path     string   // the config file in use, "" for environment only
	warnings []string // value-free
	skipped  []config.Skip
}

// loadEffective discovers and loads the config file, then resolves the precedence. env is the environment
// after the ADR-026 rule (cirakEnv). Nothing is started and no secret is read.
func loadEffective(f serveFlags, env func(string) string, uid uint32, home func() (string, error)) (*loaded, error) {
	return loadEffectiveOverlay(f, env, uid, home, true)
}

// loadEffectiveOverlay is loadEffective with the console's overlay (SETTINGS-S1 3/3, D202) switched on or off: off is the operator's own result, the one that names settings.dir.
func loadEffectiveOverlay(f serveFlags, env func(string) string, uid uint32, home func() (string, error), withOverlay bool) (*loaded, error) {
	path, _, skipped, err := locateConfigFull(f.config, env, home)
	if err != nil {
		return nil, err
	}
	var file *config.File
	if path != "" {
		if file, err = config.Load(path, uid); err != nil {
			return nil, err
		}
	}
	res, err := config.Resolve(config.Input{Env: env, File: file, Flags: f.asMap()})
	if err != nil {
		return nil, err
	}
	if dir := res.Get("CIRAK_SETTINGS_DIR"); withOverlay && dir != "" { // the operator's result names where the console's file is; the overlay sits between the environment and his file
		ov, err := config.ReadOverlay(dir, uid)
		if err != nil {
			return nil, err
		}
		if ov != nil {
			if res, err = config.Resolve(config.Input{Env: env, File: file, Overlay: ov, Flags: f.asMap()}); err != nil {
				return nil, err
			}
		}
	}
	l := &loaded{res: res, path: path, skipped: skipped, warnings: append([]string(nil), res.Warnings...)}
	if path != "" && env("INVOCATION_ID") != "" && !isSystemPath(path) && !isOwnUserService(path, env, home) {
		l.warnings = append(l.warnings, "config file "+path+" is a per-user file used by a service run; a service should use "+systemConfigPath+" (ADR-027 section 5)")
	}
	return l, nil
}

// floorViolations is the floor of D200 (8) on the merged result (SETTINGS-S1): the one function that `config check` and the start both ask. Each line names keys and a closed reason, never a
// value. home is the user's home (the keys of ~/.claude are held); an unreadable home holds none of them.
func (l *loaded) floorViolations(home func() (string, error)) []string {
	h := ""
	if home != nil {
		h, _ = home()
	}
	var out []string
	for _, v := range config.CheckFloor(config.FloorInput{Get: l.res.Get, ConfigFile: l.path, Home: h}) {
		out = append(out, v.String())
	}
	return out
}

func isSystemPath(p string) bool { return p == systemConfigPath }

// describePath is the startup log line: the path in use, or the absence of a file. Never a value.
func (l *loaded) describePath() string {
	if l.path == "" {
		return "config: no config file (environment only)"
	}
	return "config: using " + l.path
}

// skipLines are the startup log lines (one per candidate, path and reason, never a value) for the discovered
// candidates that were passed over. They are not in warnings: a skipped candidate is the expected case under
// ProtectHome and must not make `cirak doctor` exit 1.
func (l *loaded) skipLines() []string {
	var out []string
	for _, s := range l.skipped {
		out = append(out, "config: skipped candidate "+s.Path+": "+s.Reason+"; continuing")
	}
	return out
}

var nowFunc = time.Now

func processHome() (string, error) { return os.UserHomeDir() }

// lstatFn is the probe of the discovery; a test replaces it to make a path fail with EACCES, which root cannot.
var lstatFn config.Lstater = os.Lstat

// isOwnUserService reports whether the process runs as the user service that cirak itself wrote for this config
// (D40, ADR-029): the user unit carries the cirak marker in its header and names this config file. A system unit,
// a unit somebody else wrote and a unit for another config keep the ADR-027 section 5 warning.
func isOwnUserService(path string, env func(string) string, home func() (string, error)) bool {
	base := env("XDG_CONFIG_HOME")
	if base == "" {
		h, err := home()
		if err != nil || h == "" {
			return false
		}
		base = filepath.Join(h, ".config")
	}
	data, err := readCapped(filepath.Join(base, "systemd", "user", unitName), 64<<10)
	if err != nil || !hasServiceMarker(data) {
		return false
	}
	// the line must be a line of its own: a comment that quotes it, or a longer path, does not count (#687 F4)
	for _, line := range strings.Split(string(data), "\n") {
		if line == "Environment=CIRAK_CONFIG="+path {
			return true
		}
	}
	return false
}
