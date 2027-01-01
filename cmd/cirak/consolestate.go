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
}

// Down says the unit is installed and enabled and nothing runs: the case the person has to hear about.
func (c consoleUnit) Down() bool { return c.Installed && c.Enabled && !c.Active }

// consoleUnit reads the state of cirak-console.service from the user manager. ok is false when it could not be read or there is no user manager (nothing is said then).
func (s *service) consoleUnit(ctx context.Context) (consoleUnit, bool) {
	if s.kind(ctx) != serviceSystemdUser {
		return consoleUnit{}, false
	}
	out, err := s.d.runner.Output(ctx, "systemctl", "--user", "show", "-p", "LoadState", "-p", "UnitFileState", "-p", "ActiveState", consoleUnitName)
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
		}
	}
	c.Installed = load == "loaded"
	c.Enabled = file == "enabled" || file == "enabled-runtime"
	c.Active = c.State == "active" || c.State == "activating" || c.State == "reloading"
	return c
}

// consoleStatusLine is the plain sentence for a console that is installed and enabled: that it runs, or that it does not and what to do. "" when there is no such unit (nothing to say).
func consoleStatusLine(c consoleUnit) string {
	switch {
	case !c.Installed || !c.Enabled:
		return ""
	case c.Active:
		return "console: running (" + consoleUnitName + ")"
	}
	why := c.State
	if why == "" {
		why = "stopped"
	}
	return fmt.Sprintf("console: NOT running: %s is installed and enabled but is %s, so a proxy in front of it shows \"Bad Gateway\". Start it with: cirak restart (or systemctl --user start %s); why it ended: journalctl --user -u cirak-console", consoleUnitName, why, consoleUnitName)
}

// startConsoleIfDown starts the console when it is installed, enabled and down, and says so. An error names the command to run by hand.
func (s *service) startConsoleIfDown(ctx context.Context) ([]string, error) {
	c, ok := s.consoleUnit(ctx)
	if !ok || !c.Down() {
		return nil, nil
	}
	if err := s.d.runner.Run(ctx, "systemctl", "--user", "start", consoleUnitName); err != nil {
		return nil, fmt.Errorf("%s is installed and enabled but not running, and could not be started (%v): run `systemctl --user start %s` and read `journalctl --user -u cirak-console`", consoleUnitName, err, consoleUnitName)
	}
	fmt.Fprintf(s.d.stdout, "started %s (it was not running)\n", consoleUnitName)
	return []string{consoleUnitName}, nil
}

// consoleLine is the line of `cirak status`: "" when there is nothing to say.
func (s *service) consoleLine(ctx context.Context) string {
	c, ok := s.consoleUnit(ctx)
	if !ok {
		return ""
	}
	return consoleStatusLine(c)
}
