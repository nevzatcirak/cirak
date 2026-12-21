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
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/security"
)

// ADR-029 slice S5, decision D: `cirak token rotate`.
//
// A rotation writes a fresh token to a NEW 0600 file next to the old one and points the config at it with a deadline
// of at most 168 h. The old file is never opened for writing and the old path is never reused; the token is never
// printed. It takes effect at the next Bridge restart (ADR-019) and the connector must be added again, which the
// command says. The Bridge is restarted only on request (--restart, or a yes to the question on a terminal), and only
// through the restart guard of decision E, which runs BEFORE anything is written: a restart that cannot be made safe
// leaves the files as they were.

const tokenUsage = `usage: cirak token rotate [--config path] [--valid-for duration] [--restart] [--force]

Writes a fresh token to a new 0600 file next to the current one, points the config at it (token.file and a
token.expires, 168h from now unless --valid-for says otherwise) and tells you what the rotation costs. The token is
never printed. The old file is not touched; its token stays valid until the Bridge restarts. --valid-for takes a Go
duration (for example 24h or 336h), at least 1m, and may not exceed limits.token_max_lifetime (itself at most 720h):
above it the command refuses, writes nothing and names the key to raise. Without --valid-for the deadline is 168h, or
limits.token_max_lifetime when that is smaller. --restart (or a yes to the question on a terminal) stops and starts
the user service after the restart guard says no execution is in flight; --force overrides the guard.
`

type tokenDeps struct {
	serviceDeps
	now    func() time.Time
	random io.Reader
}

type tokenFlags struct {
	config         string
	restart, force bool
	validFor       time.Duration // --valid-for; validForSet says it was given
	validForSet    bool
}

// minValidFor is the shortest deadline --valid-for accepts: a rotation that expires at once is not a rotation (the deadline is written in whole seconds).
const minValidFor = time.Minute

// parseValidFor reads --valid-for: a Go duration in [1m, the 720h ceiling]. The bound of limits.token_max_lifetime is checked once the config is loaded.
func parseValidFor(s string) (time.Duration, error) {
	d, err := time.ParseDuration(s)
	if err != nil || d < minValidFor || d > security.TokenMaxLifetimeCeiling {
		return 0, fmt.Errorf("--valid-for must be a Go duration of at least %s and at most %s, such as 168h (got %q)", minValidFor, shortDur(security.TokenMaxLifetimeCeiling), s)
	}
	return d, nil
}

// shortDur writes a whole number of hours as 168h, any other duration as Go does.
func shortDur(d time.Duration) string {
	if d%time.Hour == 0 {
		return fmt.Sprintf("%dh", d/time.Hour)
	}
	return d.String()
}

func parseTokenFlags(args []string, stdout, stderr io.Writer) (tokenFlags, error) {
	var f tokenFlags
	fs := flag.NewFlagSet("token rotate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&f.config, "config", "", "path of the config file (the default path is used when omitted)")
	validFor := fs.String("valid-for", "", "how long the new token is valid, a Go duration of at least 1m, such as 168h (default 168h; at most limits.token_max_lifetime, itself at most 720h)")
	fs.BoolVar(&f.restart, "restart", false, "restart the user service after the rotation (through the restart guard)")
	fs.BoolVar(&f.force, "force", false, "continue although an execution is in flight")
	// help is asked for, so it goes to standard output; a mistake keeps its message on standard error
	fs.Usage = func() {
		fmt.Fprint(stdout, tokenUsage)
		fs.SetOutput(stdout)
		fs.PrintDefaults()
		fs.SetOutput(stderr)
	}
	if err := fs.Parse(args); err != nil {
		return f, err
	}
	if fs.NArg() != 0 {
		return f, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	fs.Visit(func(x *flag.Flag) { f.validForSet = f.validForSet || x.Name == "valid-for" })
	if f.validForSet {
		d, err := parseValidFor(*validFor)
		if err != nil {
			return f, err
		}
		f.validFor = d
	}
	return f, nil
}

// runToken is the `token` command. Exit codes: 0 done, 1 refused or failed, 2 usage error.
func runToken(args []string, d tokenDeps) int {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprint(d.stdout, tokenUsage)
		return 0
	}
	if len(args) == 0 || args[0] != "rotate" {
		fmt.Fprint(d.stderr, tokenUsage)
		return 2
	}
	f, err := parseTokenFlags(args[1:], d.stdout, d.stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		fmt.Fprintln(d.stderr, "token rotate:", err)
		return 2
	}
	cfg, err := d.load(serveFlags{config: f.config})
	if err != nil {
		fmt.Fprintln(d.stderr, "token rotate:", err)
		return 1
	}
	if noConfig(cfg.Path, f.config, cfg.EnvConfigured) {
		fmt.Fprintln(d.stderr, noConfigLine)
		return 1
	}
	warnRoot(d.stderr, d.uid) // after the no-config check: a root with no config sees the one line only (#678 P3-3)
	r := &rotation{d: d, cfg: cfg, f: f}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if err := r.run(ctx); err != nil {
		fmt.Fprintln(d.stderr, "token rotate:", err)
		return 1
	}
	return 0
}

type rotation struct {
	d   tokenDeps
	cfg serviceConfig
	f   tokenFlags
}

var rotatedSuffix = regexp.MustCompile(`-\d{8}T\d{6}Z(-\d+)?$`)

func (r *rotation) run(ctx context.Context) error {
	cfg := r.cfg
	switch {
	case cfg.Path == "":
		return errors.New("there is no config file: a rotation edits token.file and token.expires of the config; with an environment-only setup change CIRAK_TOKEN_FILE and CIRAK_TOKEN_EXPIRES yourself")
	case cfg.TokenCredential:
		return errors.New("the token comes from a systemd credential (token.credential): it is rotated where the unit loads it from, not by this command")
	case len(cfg.TokenElsewhere) > 0:
		return fmt.Errorf("%s comes from a flag or the environment, which wins over the config file: editing the file would change nothing; change it where it is set", strings.Join(cfg.TokenElsewhere, " and "))
	case cfg.TokenFile == "":
		return errors.New("the config names no token file (token.file)")
	}
	old := cfg.TokenFile
	if !filepath.IsAbs(old) || filepath.Clean(old) != old {
		return fmt.Errorf("token.file must be an absolute canonical path, not %q", old)
	}
	if info, err := os.Lstat(old); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("the current token file %s is not a regular file: refusing to rotate from it", old)
	}
	dir := filepath.Dir(old)
	if err := checkTargetDir(dir); err != nil {
		return fmt.Errorf("the new token file would go next to the old one, but %w", err)
	}
	maxLife, err := security.ParseTokenMaxLifetime(cfg.TokenMaxLifetime)
	if err != nil {
		return fmt.Errorf("limits.token_max_lifetime: %w", err)
	}
	life := tokenValidity
	if maxLife < life {
		life = maxLife
	}
	if r.f.validForSet {
		// an explicit deadline is never silently shortened: above the limit the command refuses before anything is written and names the key to raise
		if r.f.validFor > maxLife {
			return fmt.Errorf("--valid-for %s is above limits.token_max_lifetime (%s): raise limits.token_max_lifetime (CIRAK_TOKEN_MAX_LIFETIME) in the config to at least %s first (it may not exceed %s); nothing was written",
				shortDur(r.f.validFor), shortDur(maxLife), shortDur(r.f.validFor), shortDur(security.TokenMaxLifetimeCeiling))
		}
		life = r.f.validFor
	}
	now := r.d.now().UTC().Truncate(time.Second)
	expires := now.Add(life)

	// The service state decides whether a restart is possible at all; the guard runs before anything is written.
	s := &service{d: r.d.serviceDeps, cfg: cfg}
	active, note, err := r.serviceActive(ctx, s)
	if err != nil {
		return err // --restart with a service state that cannot be read: nothing is written
	}
	restart := r.f.restart
	startOnly := false
	if restart && !active {
		restart = false
		if s.canStartStopped(ctx) {
			// task #1491: a stopped service has no execution to lose, so there is no stop and no guard (ADR-029 E: the guard protects a Bridge that is about to end); the
			// rotation ends with the same start `cirak start` makes
			restart, startOnly = true, true
			note = "the service was not running: it is started below, so the new token is in use at once"
		} else if note == "" {
			note = "the service is not running and cirak cannot start it here (no user service manager, or the unit is not cirak's): the new token is used the next time it starts; run cirak start"
		}
	}
	if !restart && active && r.d.isTTY {
		ok, err := r.askRestart()
		if err != nil {
			return err
		}
		restart = ok
	}
	if restart && !startOnly {
		if err := s.guard(ctx, r.f.force); err != nil {
			return err
		}
	}

	token, err := r.newToken()
	if err != nil {
		return err
	}
	newPath, err := r.writeNewToken(dir, old, token, now)
	if err != nil {
		return err
	}
	backup, err := r.pointConfigAt(newPath, expires, now)
	if err != nil {
		_ = os.Remove(newPath) // the file this run created (O_EXCL); the old one was never touched
		return err
	}
	out := r.d.stdout
	fmt.Fprintf(out, "wrote %s (mode 0600)\n", newPath)
	fmt.Fprintf(out, "backup: %s\n", backup)
	fmt.Fprintf(out, "config %s: token.file now names the new file; token.expires is %s\n", cfg.Path, expires.Format(time.RFC3339))
	fmt.Fprintf(out, "The old token file %s is untouched and its old token stays valid until the Bridge restarts (stopping the service revokes it at once).\n", old)
	fmt.Fprintln(out, "What this costs: the new token takes effect at the next Bridge restart (ADR-019). The connector's header cannot be edited in place:")
	fmt.Fprintf(out, "remove the connector in claude.ai and add it again with the new token; it is in %s and is never printed here.\n", newPath)
	if note != "" {
		fmt.Fprintln(out, note)
	}
	if !restart {
		fmt.Fprintln(out, "To use it now: cirak stop && cirak start (or run cirak token rotate --restart next time). Both go through the restart guard.")
		return nil
	}
	if startOnly {
		fmt.Fprintln(out, "Starting the user service (it was stopped, so there is no execution to protect):")
		if err := s.start(ctx); err != nil {
			return fmt.Errorf("the rotation is written but the service did not start: %w; run cirak start (a service a firewall unit stopped needs its firewall refresh to pass first, see docs/runbooks/BRIDGE_DOWN.md)", err)
		}
		fmt.Fprintln(out, "Started: the new token is in use. Remove the connector in claude.ai and add it again.")
		return nil
	}
	fmt.Fprintln(out, "Restarting the user service through the restart guard:")
	if err := s.stop(ctx, r.f.force); err != nil {
		return fmt.Errorf("the rotation is written but the service was not restarted: %w", err)
	}
	if err := s.start(ctx); err != nil {
		return fmt.Errorf("the service was stopped but did not start again: %w", err)
	}
	fmt.Fprintln(out, "Restarted: the new token is in use. Remove the connector in claude.ai and add it again.")
	return nil
}

// serviceActive reports whether the user service runs. An answer that cannot be read is "not active" for a plain
// rotation (no restart is offered) and a refusal for --restart (fail closed).
func (r *rotation) serviceActive(ctx context.Context, s *service) (bool, string, error) {
	k := s.kind(ctx)
	if _, notOurs := s.notOurs(k); notOurs {
		return false, "", nil
	}
	switch {
	case isSystemd(k):
		active, err := s.systemdActive(ctx, k)
		if err != nil {
			if r.f.restart {
				return false, "", fmt.Errorf("the state of the user service could not be read (%v), so a restart cannot be made safely: nothing was written; rotate without --restart, or fix the service manager first", err)
			}
			return false, "", nil
		}
		return active, "", nil
	case isLaunchd(k):
		_, err := s.d.runner.Output(ctx, "launchctl", "print", s.launchTarget(k))
		return err == nil, "", nil
	}
	return false, "", nil
}

// canStartStopped reports whether cirak's own user or agent unit is installed and stopped, so that a start is the same thing `cirak start` does. A foreground
// scope and a unit cirak did not write are not started here.
func (s *service) canStartStopped(ctx context.Context) bool {
	k := s.kind(ctx)
	if k == serviceForeground {
		return false
	}
	_, notOurs := s.notOurs(k)
	return !notOurs
}

func (r *rotation) askRestart() (bool, error) {
	fmt.Fprint(r.d.stdout, "Restart the service now to use the new token? The connector must then be added again. [y/N] ")
	line, err := bufio.NewReader(r.d.stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	a := strings.ToLower(strings.TrimSpace(line))
	fmt.Fprintln(r.d.stdout)
	return a == "y" || a == "yes", nil
}

func (r *rotation) newToken() (string, error) {
	raw := make([]byte, tokenChars*3/4)
	if _, err := io.ReadFull(r.d.random, raw); err != nil {
		return "", errors.New("no randomness to generate a token")
	}
	tok := base64.RawURLEncoding.EncodeToString(raw)
	if len(tok) != tokenChars {
		return "", errors.New("internal: token length")
	}
	return tok, nil
}

// writeNewToken creates the new file exclusively (it never replaces anything) beside the old one, under a name that
// is the old name plus the rotation time. The old path is never a candidate.
func (r *rotation) writeNewToken(dir, old, token string, now time.Time) (string, error) {
	base := rotatedSuffix.ReplaceAllString(filepath.Base(old), "")
	for i := 1; i <= 9; i++ {
		name := base + "-" + stamp(now)
		if i > 1 {
			name += fmt.Sprintf("-%d", i)
		}
		p := filepath.Join(dir, name)
		if p == old {
			continue
		}
		if _, err := os.Lstat(p); err == nil {
			continue
		}
		if err := createExclusive(p, []byte(token+"\n"), 0o600); err != nil {
			if _, e2 := os.Lstat(p); e2 == nil {
				continue // lost a race for the name: take the next one
			}
			return "", err
		}
		return p, nil
	}
	return "", errors.New("no free name for the new token file next to the old one")
}

// pointConfigAt rewrites token.file and token.expires of the config file and keeps every other key. The old config
// is backed up first and replaced atomically; the result is validated with the strict parser before it is written.
func (r *rotation) pointConfigAt(newPath string, expires, now time.Time) (string, error) {
	data, err := readNoFollow(r.cfg.Path)
	if err != nil {
		return "", fmt.Errorf("cannot read the config %s: %w", r.cfg.Path, unwrapErr(err))
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil || m == nil {
		return "", fmt.Errorf("the config %s is not a JSON object", r.cfg.Path)
	}
	tok, _ := m["token"].(map[string]any)
	if tok == nil {
		if _, present := m["token"]; present {
			return "", errors.New("the config's token key is not an object")
		}
		tok = map[string]any{}
	}
	tok["file"] = newPath
	tok["expires"] = expires.Format(time.RFC3339)
	m["token"] = tok
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return "", err
	}
	out = append(out, '\n')
	if _, err := config.Parse(out); err != nil {
		return "", fmt.Errorf("the rewritten config would not pass the strict parser (%v): nothing was changed", err)
	}
	backup, err := backupAndReplace(r.cfg.Path, out, 0o600, stamp(now), r.d.random)
	if err != nil {
		return "", fmt.Errorf("cannot rewrite the config: %w", err)
	}
	return backup, nil
}

func productionTokenDeps(getenv func(string) string) tokenDeps {
	return tokenDeps{serviceDeps: productionServiceDeps(getenv), now: time.Now, random: rand.Reader}
}
