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

const tokenUsage = `usage: cirak token rotate [--config path] [--restart] [--force]

Writes a fresh token to a new 0600 file next to the current one, points the config at it (token.file and a
token.expires of at most 168h) and tells you what the rotation costs. The token is never printed. The old file is not
touched; its token stays valid until the Bridge restarts. --restart (or a yes to the question on a terminal) stops and
starts the user service after the restart guard says no execution is in flight; --force overrides the guard.
`

type tokenDeps struct {
	serviceDeps
	now    func() time.Time
	random io.Reader
}

type tokenFlags struct {
	config         string
	restart, force bool
}

func parseTokenFlags(args []string, stdout, stderr io.Writer) (tokenFlags, error) {
	var f tokenFlags
	fs := flag.NewFlagSet("token rotate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&f.config, "config", "", "path of the config file (the default path is used when omitted)")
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
	if d.uid == 0 {
		fmt.Fprintln(d.stderr, "token rotate: refusing to run as root: the new token file would belong to root and the service could not read it; rotate a system service's token as the service user (cirak init --force --token-file <new>)")
		return 1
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
	now := r.d.now().UTC().Truncate(time.Second)
	expires := now.Add(life)

	// The service state decides whether a restart is possible at all; the guard runs before anything is written.
	s := &service{d: r.d.serviceDeps, cfg: cfg}
	active, note, err := r.serviceActive(ctx, s)
	if err != nil {
		return err // --restart with a service state that cannot be read: nothing is written
	}
	restart := r.f.restart
	if restart && !active {
		restart = false
		if note == "" {
			note = "the service is not running (nothing to restart): the new token is used the next time it starts"
		}
	}
	if !restart && active && r.d.isTTY {
		ok, err := r.askRestart()
		if err != nil {
			return err
		}
		restart = ok
	}
	if restart {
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
	switch s.kind(ctx) {
	case serviceSystemdUser:
		active, err := s.systemdActive(ctx)
		if err != nil {
			if r.f.restart {
				return false, "", fmt.Errorf("the state of the user service could not be read (%v), so a restart cannot be made safely: nothing was written; rotate without --restart, or fix the service manager first", err)
			}
			return false, "", nil
		}
		return active, "", nil
	case serviceLaunchdAgent:
		_, err := s.d.runner.Output(ctx, "launchctl", "print", s.launchTarget())
		return err == nil, "", nil
	}
	return false, "", nil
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
