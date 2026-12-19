package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// Task #1308 (D85 item 1): `cirak autoupdate on|off|status`. An OPT-IN timer that runs `cirak upgrade --channel <c> --if-idle` as the service user and nothing else: no root, no
// --force, no shell. It skips (exit 0) when anything is in flight or a guard is held, installs through the ordinary verified path otherwise, and rolls back when the post-start
// check fails (the upgrade keeps one previous binary). Linux: a systemd user timer. macOS: a launchd agent. Anywhere else: a clear refusal. Nothing is written until `on`.

const (
	autoSvcUnit   = "cirak-autoupdate.service"
	autoTimerUnit = "cirak-autoupdate.timer"
	autoLabel     = "com.nevzatcirak.cirak.autoupdate"
	autoMarker    = "# written by cirak autoupdate (task #1308); `cirak autoupdate off` removes it"
)

// autoBinaryPattern is the binary path a unit may carry: absolute, and only characters that need no quoting in a unit or a property list argument.
var autoBinaryPattern = regexp.MustCompile(`^/[A-Za-z0-9_./+@-]+$`)

type autoupdateDeps struct {
	goos       string
	uid        int
	getenv     func(string) string
	home       func() (string, error)
	executable func() (string, error)
	runner     serviceRunner
	stdout     io.Writer
	stderr     io.Writer
}

func productionAutoupdateDeps(getenv func(string) string) autoupdateDeps {
	return autoupdateDeps{goos: runtime.GOOS, uid: os.Geteuid(), getenv: getenv, home: os.UserHomeDir, executable: os.Executable, runner: execServiceRunner{}, stdout: os.Stdout, stderr: os.Stderr}
}

const autoUsage = "usage: cirak autoupdate on [--channel stable|rc] | off | status\n"

func runAutoupdate(args []string, d autoupdateDeps) int {
	if len(args) == 0 {
		fmt.Fprint(d.stderr, autoUsage)
		return 2
	}
	sub, rest := args[0], args[1:]
	fs := flag.NewFlagSet("autoupdate "+sub, flag.ContinueOnError)
	fs.SetOutput(d.stderr)
	channel := new(string)
	if sub == "on" {
		channel = fs.String("channel", "stable", "stable or rc")
	}
	if err := fs.Parse(rest); err != nil {
		return 2
	}
	if (sub != "on" && sub != "off" && sub != "status") || fs.NArg() != 0 {
		fmt.Fprint(d.stderr, autoUsage)
		return 2
	}
	if sub == "on" && *channel != "stable" && *channel != "rc" {
		fmt.Fprintf(d.stderr, "autoupdate: --channel must be stable or rc, got %q\n", *channel)
		return 2
	}
	a := &autoupdater{d: d}
	var err error
	switch sub {
	case "on":
		err = a.on(*channel)
	case "off":
		err = a.off()
	default:
		err = a.status()
	}
	if err != nil {
		fmt.Fprintln(d.stderr, "autoupdate:", err)
		return 1
	}
	return 0
}

type autoupdater struct{ d autoupdateDeps }

func (a *autoupdater) ctx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 60*time.Second)
}

// binary is the resolved path of the running binary, refused when a package manager owns it (it could not be replaced) or when it needs quoting.
func (a *autoupdater) binary() (string, error) {
	// the path as started and the path it resolves to are both looked at: a package manager's link (brew) points into its own tree
	raw, err := a.d.executable()
	if err != nil {
		return "", err
	}
	if cmd := packageManager(raw, a.d.goos); cmd != "" {
		return "", fmt.Errorf("cirak at %s is installed by a package manager, which updates it: run %s instead", raw, cmd)
	}
	exe, err := resolveExecutable(a.d.executable)
	if err != nil {
		return "", err
	}
	if cmd := packageManager(exe, a.d.goos); cmd != "" {
		return "", fmt.Errorf("cirak at %s is installed by a package manager, which updates it: run %s instead", exe, cmd)
	}
	if !autoBinaryPattern.MatchString(exe) {
		return "", fmt.Errorf("the binary path %q holds a character a unit cannot carry unquoted; install cirak under a plain path first", exe)
	}
	return exe, nil
}

func (a *autoupdater) refuseRoot() error {
	if a.d.uid == 0 {
		return errors.New("refusing to run as root: the update timer belongs to the service user (run it as the user that owns the Cirak service)")
	}
	return nil
}

func (a *autoupdater) systemdDir() (string, error) {
	base := a.d.getenv("XDG_CONFIG_HOME")
	if base == "" {
		h, err := a.d.home()
		if err != nil {
			return "", err
		}
		base = filepath.Join(h, ".config")
	}
	return filepath.Join(base, "systemd", "user"), nil
}

func (a *autoupdater) plistPath() (string, error) {
	h, err := a.d.home()
	if err != nil {
		return "", err
	}
	return filepath.Join(h, "Library", "LaunchAgents", autoLabel+".plist"), nil
}

func (a *autoupdater) supported() error {
	switch a.d.goos {
	case "linux", "darwin":
		return nil
	}
	return fmt.Errorf("automatic updates are supported with systemd (linux) and launchd (macOS) only; this is %s: run `cirak upgrade` yourself", a.d.goos)
}

func (a *autoupdater) on(channel string) error {
	if err := a.supported(); err != nil {
		return err
	}
	if err := a.refuseRoot(); err != nil {
		return err
	}
	exe, err := a.binary()
	if err != nil {
		return err
	}
	if a.d.goos == "darwin" {
		return a.onLaunchd(exe, channel)
	}
	return a.onSystemd(exe, channel)
}

func (a *autoupdater) onSystemd(exe, channel string) error {
	ctx, cancel := a.ctx()
	defer cancel()
	if _, err := a.d.runner.Output(ctx, "systemctl", "--user", "show-environment"); err != nil {
		return errors.New("there is no systemd user manager to run the timer (is this a login session? try `loginctl enable-linger`); nothing was written")
	}
	dir, err := a.systemdDir()
	if err != nil {
		return err
	}
	svc, tim := filepath.Join(dir, autoSvcUnit), filepath.Join(dir, autoTimerUnit)
	for _, p := range []string{svc, tim} {
		if data, err := os.ReadFile(p); err == nil && !bytes.Contains(data, []byte(autoMarker)) {
			return fmt.Errorf("%s exists but was not written by cirak autoupdate; leaving it in place", p)
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("cannot create %s: %w", dir, err)
	}
	service := fmt.Sprintf(`%s
[Unit]
Description=Cirak automatic update (opt-in, installs only when idle)

[Service]
Type=oneshot
ExecStart=%s upgrade --channel %s --if-idle
`, autoMarker, exe, channel)
	timer := fmt.Sprintf(`%s
[Unit]
Description=Cirak automatic update timer (opt-in)

[Timer]
OnCalendar=daily
RandomizedDelaySec=1h
Persistent=true
Unit=%s

[Install]
WantedBy=timers.target
`, autoMarker, autoSvcUnit)
	if err := writeAtomic(svc, []byte(service), 0o644); err != nil {
		return err
	}
	if err := writeAtomic(tim, []byte(timer), 0o644); err != nil {
		return err
	}
	if err := a.d.runner.Run(ctx, "systemctl", "--user", "daemon-reload"); err != nil {
		return fmt.Errorf("systemctl --user daemon-reload: %w", err)
	}
	if err := a.d.runner.Run(ctx, "systemctl", "--user", "enable", "--now", autoTimerUnit); err != nil {
		return fmt.Errorf("systemctl --user enable --now %s: %w", autoTimerUnit, err)
	}
	fmt.Fprintf(a.d.stdout, "autoupdate is on (channel %s): %s runs daily, installs only when idle, rolls back on a failed start\nwrote %s and %s\nturn it off with: cirak autoupdate off\n", channel, autoTimerUnit, svc, tim)
	return nil
}

func (a *autoupdater) onLaunchd(exe, channel string) error {
	plist, err := a.plistPath()
	if err != nil {
		return err
	}
	if data, err := os.ReadFile(plist); err == nil && !bytes.Contains(data, []byte("written by cirak autoupdate")) {
		return fmt.Errorf("%s exists but was not written by cirak autoupdate; leaving it in place", plist)
	}
	data := renderAutoPlist(exe, channel)
	if err := os.MkdirAll(filepath.Dir(plist), 0o755); err != nil {
		return fmt.Errorf("cannot create %s: %w", filepath.Dir(plist), err)
	}
	ctx, cancel := a.ctx()
	defer cancel()
	domain := fmt.Sprintf("gui/%d", a.d.uid)
	// an agent that is already loaded is replaced: bootout first (its absence is not an error)
	_ = a.d.runner.Run(ctx, "launchctl", "bootout", domain+"/"+autoLabel)
	if err := writeAtomic(plist, []byte(data), 0o644); err != nil {
		return err
	}
	if err := a.d.runner.Run(ctx, "launchctl", "bootstrap", domain, plist); err != nil {
		return fmt.Errorf("launchctl bootstrap: %w", err)
	}
	fmt.Fprintf(a.d.stdout, "autoupdate is on (channel %s): a launchd agent runs daily, installs only when idle\nwrote %s\nturn it off with: cirak autoupdate off\n", channel, plist)
	return nil
}

func renderAutoPlist(exe, channel string) string {
	esc := func(s string) string {
		var b bytes.Buffer
		_ = xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!-- written by cirak autoupdate (task #1308); `+"`cirak autoupdate off`"+` removes it -->
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
		<string>%s</string>
		<string>upgrade</string>
		<string>--channel</string>
		<string>%s</string>
		<string>--if-idle</string>
	</array>
	<key>StartCalendarInterval</key>
	<dict>
		<key>Hour</key>
		<integer>4</integer>
		<key>Minute</key>
		<integer>17</integer>
	</dict>
</dict>
</plist>
`, autoLabel, esc(exe), esc(channel))
}

func (a *autoupdater) off() error {
	if err := a.supported(); err != nil {
		return err
	}
	if err := a.refuseRoot(); err != nil {
		return err
	}
	ctx, cancel := a.ctx()
	defer cancel()
	if a.d.goos == "darwin" {
		plist, err := a.plistPath()
		if err != nil {
			return err
		}
		data, rerr := os.ReadFile(plist)
		if errors.Is(rerr, os.ErrNotExist) {
			fmt.Fprintln(a.d.stdout, "autoupdate is off (no agent is installed)")
			return nil
		}
		if rerr != nil {
			return rerr
		}
		if !bytes.Contains(data, []byte("written by cirak autoupdate")) {
			return fmt.Errorf("%s was not written by cirak autoupdate; leaving it in place", plist)
		}
		_ = a.d.runner.Run(ctx, "launchctl", "bootout", fmt.Sprintf("gui/%d/%s", a.d.uid, autoLabel))
		if err := os.Remove(plist); err != nil {
			return err
		}
		fmt.Fprintf(a.d.stdout, "autoupdate is off (removed %s)\n", plist)
		return nil
	}
	dir, err := a.systemdDir()
	if err != nil {
		return err
	}
	svc, tim := filepath.Join(dir, autoSvcUnit), filepath.Join(dir, autoTimerUnit)
	present := false
	for _, p := range []string{svc, tim} {
		data, err := os.ReadFile(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !bytes.Contains(data, []byte(autoMarker)) {
			return fmt.Errorf("%s was not written by cirak autoupdate; leaving it in place", p)
		}
		present = true
	}
	if !present {
		fmt.Fprintln(a.d.stdout, "autoupdate is off (nothing is installed)")
		return nil
	}
	_ = a.d.runner.Run(ctx, "systemctl", "--user", "disable", "--now", autoTimerUnit)
	for _, p := range []string{tim, svc} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	_ = a.d.runner.Run(ctx, "systemctl", "--user", "daemon-reload")
	fmt.Fprintln(a.d.stdout, "autoupdate is off (timer disabled, units removed)")
	return nil
}

func (a *autoupdater) status() error {
	if err := a.supported(); err != nil {
		return err
	}
	ctx, cancel := a.ctx()
	defer cancel()
	if a.d.goos == "darwin" {
		plist, err := a.plistPath()
		if err != nil {
			return err
		}
		data, rerr := os.ReadFile(plist)
		if rerr != nil || !bytes.Contains(data, []byte("written by cirak autoupdate")) {
			fmt.Fprintln(a.d.stdout, "autoupdate: off")
			return nil
		}
		fmt.Fprintf(a.d.stdout, "autoupdate: on (launchd agent %s, channel %s)\n", autoLabel, plistChannel(string(data)))
		return nil
	}
	dir, err := a.systemdDir()
	if err != nil {
		return err
	}
	data, rerr := os.ReadFile(filepath.Join(dir, autoSvcUnit))
	if rerr != nil || !bytes.Contains(data, []byte(autoMarker)) {
		fmt.Fprintln(a.d.stdout, "autoupdate: off")
		return nil
	}
	enabled, _ := a.d.runner.Output(ctx, "systemctl", "--user", "is-enabled", autoTimerUnit)
	active, _ := a.d.runner.Output(ctx, "systemctl", "--user", "is-active", autoTimerUnit)
	fmt.Fprintf(a.d.stdout, "autoupdate: on (channel %s; timer %s, %s)\n", unitChannel(string(data)), strings.TrimSpace(string(enabled)), strings.TrimSpace(string(active)))
	return nil
}

func unitChannel(unit string) string {
	m := regexp.MustCompile(`(?m)^ExecStart=\S+ upgrade --channel (\S+) --if-idle`).FindStringSubmatch(unit)
	if m == nil {
		return "unknown"
	}
	return m[1]
}

func plistChannel(p string) string {
	m := regexp.MustCompile(`<string>--channel</string>\s*<string>([^<]+)</string>`).FindStringSubmatch(p)
	if m == nil {
		return "unknown"
	}
	return m[1]
}

// writeAtomic writes data to a fresh temporary file in the target's directory and renames it over the target: a reader never sees half a unit.
func writeAtomic(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".cirak-autoupdate-*")
	if err != nil {
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	name := tmp.Name()
	fail := func(err error) error {
		tmp.Close()
		_ = os.Remove(name)
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	if _, err := tmp.Write(data); err != nil {
		return fail(err)
	}
	if err := tmp.Chmod(mode); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("cannot write %s: %w", path, err)
	}
	return nil
}
