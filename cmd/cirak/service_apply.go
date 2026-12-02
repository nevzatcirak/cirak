package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// R2-9 (rc.2 maintainer finding, #685): a service that is already running keeps the config it started with. After
// `init --force` the file on disk is newer than the process, and `start` (an idempotent enable --now) used to leave the
// OLD config running while `status` printed the new one. cirak now records which config a start applied (the digest of
// the file, in the user's state directory), refuses a `start` over a stale running service, says so in `status`, and
// offers `cirak restart` (the restart guard, ADR-010).

// applied is what cirak knows about the running service and the config file on disk.
type applied int

const (
	appliedUnknown applied = iota // no record of the start (an older start, a start by systemctl, another config)
	appliedYes                    // the config on disk is the one the last cirak start/restart applied
	appliedNo                     // the file changed after that start
)

const staleConfigMessage = "cirak is running with an older config than the file on disk; run `cirak restart` to apply it (it refuses while an execution is in flight; --force overrides)"

// configDigest is the SHA-256 of the config file (at most 1 MiB).
func configDigest(path string) (string, error) {
	data, err := readCapped(path, 1<<20)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// recordPath is the file that remembers which config the last cirak start applied: <state>/cirak/start-record, in the
// invoking user's own state directory.
func (s *service) recordPath() (string, error) {
	base := s.d.getenv("XDG_STATE_HOME")
	if base == "" {
		h, err := s.d.home()
		if err != nil || h == "" {
			return "", fmt.Errorf("no home directory for the start record")
		}
		base = filepath.Join(h, ".local", "state")
	}
	return filepath.Join(base, "cirak", "start-record"), nil
}

// recordApplied remembers the digest of the config file a start has just applied. A failure is a note, never an error:
// the service is already started.
func (s *service) recordApplied() {
	if s.cfg.Path == "" {
		return
	}
	sum, err := configDigest(s.cfg.Path)
	if err == nil {
		var p string
		if p, err = s.recordPath(); err == nil {
			if err = os.MkdirAll(filepath.Dir(p), 0o700); err == nil {
				err = putFile(p, []byte("config="+s.cfg.Path+"\nsha256="+sum+"\n"), 0o600, rand.Reader)
			}
		}
	}
	if err != nil {
		fmt.Fprintf(s.d.stdout, "note: could not record the applied config (%v); status will say \"applied: unknown\"\n", err)
	}
}

// appliedState compares the config file on disk with the record of the last start.
func (s *service) appliedState() applied {
	p, err := s.recordPath()
	if err != nil {
		return appliedUnknown
	}
	data, err := readCapped(p, 4096)
	if err != nil {
		return appliedUnknown
	}
	var cfg, sum string
	for _, line := range strings.Split(string(data), "\n") {
		if v, ok := strings.CutPrefix(line, "config="); ok {
			cfg = v
		}
		if v, ok := strings.CutPrefix(line, "sha256="); ok {
			sum = v
		}
	}
	if cfg != s.cfg.Path || sum == "" {
		return appliedUnknown
	}
	now, err := configDigest(s.cfg.Path)
	switch {
	case err != nil:
		return appliedUnknown
	case now == sum:
		return appliedYes
	}
	return appliedNo
}

// isRunning reports whether the service of this scope is running, asking only for a service file cirak wrote.
func (s *service) isRunning(ctx context.Context, k serviceKind) bool {
	if _, notOurs := s.notOurs(k); notOurs {
		return false
	}
	switch {
	case isSystemd(k):
		active, err := s.systemdActive(ctx, k)
		return err == nil && active
	case isLaunchd(k):
		_, err := s.d.runner.Output(ctx, "launchctl", "print", s.launchTarget(k))
		return err == nil
	}
	return false
}

// probeAddress is the address `status` dials for a configured listen address: loopback for a wildcard bind.
func probeAddress(listen string) string {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return listen
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	return net.JoinHostPort(host, port)
}

// applyLines are the two status lines about a RUNNING service: whether it runs the config on disk and whether the
// configured listen address answers. They never contradict `doctor`, which reports the same listen address.
func (s *service) applyLines() []string {
	var out []string
	switch s.appliedState() {
	case appliedYes:
		out = append(out, "applied: yes")
	case appliedNo:
		out = append(out, "applied: no (the config file changed after the service started; run `cirak restart`)")
	default:
		out = append(out, "applied: unknown (no record of the last start; `cirak restart` applies the config on disk)")
	}
	if s.d.dial != nil && s.cfg.Listen != "" {
		addr := probeAddress(s.cfg.Listen)
		if err := s.d.dial(addr); err != nil {
			out = append(out, fmt.Sprintf("listening: no (nothing answers on %s)", addr))
		} else {
			out = append(out, fmt.Sprintf("listening: yes (%s)", addr))
		}
	}
	return out
}

// dialRetry is the production dial of `status`: it asks once, and while the answer is "no" keeps asking every step until the window
// ends. A service that was started a moment ago has not bound its listener yet (R3-LIVE, #809: `status` right after `start` said
// `listening: no` while the log said `Bridge listening`); a service that is really down costs the window, not a wrong answer.
func dialRetry(addr string, window, step time.Duration) error {
	deadline := time.Now().Add(window)
	for {
		err := dialOnceTimeout(addr)
		if err == nil || time.Now().Add(step).After(deadline) {
			return err
		}
		time.Sleep(step)
	}
}

func dialOnceTimeout(addr string) error {
	c, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		return err
	}
	return c.Close()
}
