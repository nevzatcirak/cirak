package main

import (
	"context"
	"fmt"
	"strings"
)

// CONSOLE-STAYS (#3126): the console gate runs as the operator's own user unit (docs/deploy/CONSOLE.md names it cirak-console.service; Cirak writes no unit for it). When that unit is installed and
// enabled and is not running, `cirak status`, `cirak doctor`, `cirak restart` and `cirak upgrade` say so in plain words with the one command that helps, and `restart` (which upgrade also uses)
// starts it. Only the fixed name is asked about, only through `systemctl --user show` and `start`; nothing here takes a unit name from the operator.

const consoleUnitName = "cirak-console.service"

// consoleUnit is what the user manager says of cirak-console.service.
type consoleUnit struct {
	Installed bool   // the unit file is loaded
	Enabled   bool   // wanted at login: enabled or enabled for this boot
	Active    bool   // running (active, or on its way up)
	State     string // the manager's own word ("failed", "inactive", ...), for the person
	Sub       string // the manager's SubState ("auto-restart": its delay before the next start)
}

// Down says the unit is installed and enabled and nothing runs: the case the person has to hear about.
func (c consoleUnit) Down() bool { return c.Installed && c.Enabled && !c.Active }

// consoleUnit reads the state of cirak-console.service from the user manager. ok is false when it could not be read or there is no user manager (nothing is said then).
func (s *service) consoleUnit(ctx context.Context) (consoleUnit, bool) {
	if s.kind(ctx) != serviceSystemdUser {
		return consoleUnit{}, false
	}
	out, err := s.d.runner.Output(ctx, "systemctl", "--user", "show", "-p", "LoadState", "-p", "UnitFileState", "-p", "ActiveState", "-p", "SubState", consoleUnitName)
	if err != nil {
		return consoleUnit{}, false
	}
	return parseConsoleUnit(string(out)), true
}

func parseConsoleUnit(out string) consoleUnit {
	var c consoleUnit
	var load, file string
	for _, line := range strings.Split(out, "\n") {
		k, v, found := strings.Cut(strings.TrimSpace(line), "=")
		if !found {
			continue
		}
		switch k {
		case "LoadState":
			load = v
		case "UnitFileState":
			file = v
		case "ActiveState":
			c.State = v
		case "SubState":
			c.Sub = v
		}
	}
	c.Installed = load == "loaded"
	c.Enabled = file == "enabled" || file == "enabled-runtime"
	c.Active = c.State == "active" || c.State == "activating" || c.State == "reloading"
	return c
}

// Restarting says the unit is in the delay before the manager starts it again (Restart=always): nothing to do, and not "running" either.
func (c consoleUnit) Restarting() bool { return c.State == "activating" && c.Sub == "auto-restart" }

// consoleStatusLine is the plain sentence for a console that is installed and enabled: that it runs, or that it does not and what to do. "" when there is no such unit (nothing to say).
func consoleStatusLine(c consoleUnit) string {
	switch {
	case !c.Installed || !c.Enabled:
		return ""
	case c.Restarting():
		return "console: restarting (" + consoleUnitName + " ended and the manager starts it again in a moment; if this stays, read: journalctl --user -u cirak-console)"
	case c.Active:
		return "console: running (" + consoleUnitName + ")"
	}
	why := c.State
	if why == "" {
		why = "stopped"
	}
	return fmt.Sprintf("console: NOT running: %s is installed and enabled but is %s, so a proxy in front of it shows \"Bad Gateway\". Start it with: cirak restart (or %s); why it ended: journalctl --user -u cirak-console", consoleUnitName, why, consoleByHand(c))
}

// consoleByHand is the command to run by hand: a unit that hit its start limit is "failed" and refuses a plain start until its failed state is reset.
func consoleByHand(c consoleUnit) string {
	if c.State == "failed" {
		return "systemctl --user reset-failed " + consoleUnitName + " && systemctl --user start " + consoleUnitName
	}
	return "systemctl --user start " + consoleUnitName
}

// startConsoleIfDown starts the console when it is installed, enabled and down, and says so. A failed unit (for example after the start limit) gets `reset-failed` first, said aloud.
// An error names the command to run by hand.
func (s *service) startConsoleIfDown(ctx context.Context) ([]string, error) {
	c, ok := s.consoleUnit(ctx)
	if !ok || !c.Down() {
		return nil, nil
	}
	if c.State == "failed" {
		if err := s.d.runner.Run(ctx, "systemctl", "--user", "reset-failed", consoleUnitName); err != nil {
			return nil, fmt.Errorf("%s is installed and enabled but failed, and its failed state could not be reset (%v): run `%s` and read `journalctl --user -u cirak-console`", consoleUnitName, err, consoleByHand(c))
		}
		fmt.Fprintf(s.d.stdout, "reset the failed state of %s (it had stopped)\n", consoleUnitName)
	}
	if err := s.d.runner.Run(ctx, "systemctl", "--user", "start", consoleUnitName); err != nil {
		return nil, fmt.Errorf("%s is installed and enabled but not running, and could not be started (%v): run `%s` and read `journalctl --user -u cirak-console`", consoleUnitName, err, consoleByHand(c))
	}
	fmt.Fprintf(s.d.stdout, "started %s (it was not running)\n", consoleUnitName)
	return []string{consoleUnitName}, nil
}

// consoleDoctorLine is the line of `cirak doctor` and whether it is a warning (the console is down): "" when there is no such unit.
func consoleDoctorLine(s *service, ctx context.Context) (string, bool) {
	c, ok := s.consoleUnit(ctx)
	if !ok {
		return "", false
	}
	return consoleStatusLine(c), c.Down()
}

// upgradeRestartUnits is what `cirak upgrade` runs at its end: the stale units are restarted and a down console is started.
func upgradeRestartUnits(s *service) func(ctx context.Context) ([]string, error) {
	return func(ctx context.Context) ([]string, error) { return s.restartStaleUnits(ctx, s.kind(ctx)) }
}

// consoleLine is the line of `cirak status`: "" when there is nothing to say.
func (s *service) consoleLine(ctx context.Context) string {
	c, ok := s.consoleUnit(ctx)
	if !ok {
		return ""
	}
	return consoleStatusLine(c)
}
