package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/nevzatcirak/cirak/internal/version"
)

// Task #1099 item 1 (live finding, rc.7): replacing the binary does not restart the other cirak user units. The console gate (cirak-console.service, `cirak
// console serve`) kept running the OLD binary after `cirak restart`, so the console changes of rc.6 and rc.7 were never live. A cirak user unit is a
// systemd user service named cirak.service or cirak-<name>.service; one is STALE when its main process runs the installed binary's path as a deleted
// file (the kernel's spelling of an executable replaced underneath a running process). Nothing here takes a unit name from the operator.

var cirakUnitPattern = regexp.MustCompile(`^cirak(-[a-z0-9][a-z0-9-]{0,40})?\.service$`)

// cirakUnitState is one cirak user unit and what it runs.
type cirakUnitState struct {
	Name    string
	Active  bool
	Stale   bool
	Checked bool // the main process was read and runs the installed binary or its replaced copy; false: not known
}

// procExeLink is the real /proc/<pid>/exe target.
func procExeLink(pid int) (string, error) { return os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe") }

// installedBinary is the path of the running cirak binary with links resolved: the path a replaced process shows in /proc.
func (s *service) installedBinary() (string, error) {
	exe, err := s.d.executable()
	if err != nil {
		return "", err
	}
	if r, rerr := filepath.EvalSymlinks(exe); rerr == nil {
		return r, nil
	}
	return exe, nil
}

// cirakUnits lists the cirak user units and marks the ones running a replaced binary. It asks systemctl --user only (list-units, show -p MainPID).
func (s *service) cirakUnits(ctx context.Context) ([]cirakUnitState, error) {
	if s.d.procExe == nil {
		return nil, nil
	}
	installed, err := s.installedBinary()
	if err != nil {
		return nil, err
	}
	out, err := s.d.runner.Output(ctx, "systemctl", "--user", "list-units", "--type=service", "--all", "--plain", "--no-legend", "--no-pager", "cirak*.service")
	if err != nil {
		return nil, fmt.Errorf("systemctl --user list-units: %w", err)
	}
	var units []cirakUnitState
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || !cirakUnitPattern.MatchString(f[0]) {
			continue
		}
		u := cirakUnitState{Name: f[0], Active: f[2] == "active"}
		if u.Active {
			if pidOut, perr := s.d.runner.Output(ctx, "systemctl", "--user", "show", "-p", "MainPID", "--value", u.Name); perr == nil {
				if pid, aerr := strconv.Atoi(strings.TrimSpace(string(pidOut))); aerr == nil && pid > 1 {
					if exe, rerr := s.d.procExe(pid); rerr == nil {
						switch exe {
						case installed + " (deleted)":
							u.Stale, u.Checked = true, true
						case installed:
							u.Checked = true
						}
					}
				}
			}
		}
		units = append(units, u)
	}
	return units, nil
}

// restartStaleUnits restarts every cirak user unit other than the Bridge's own (which the caller just restarted) that runs a replaced binary. Only the
// systemd user scope has other units to look at. A unit that cannot be restarted is named with the command to run by hand.
func (s *service) restartStaleUnits(ctx context.Context, k serviceKind) ([]string, error) {
	if k != serviceSystemdUser {
		return nil, nil
	}
	units, err := s.cirakUnits(ctx)
	if err != nil {
		// the unit list is a convenience, so the restart is not failed (the Bridge itself was restarted), but the operator is told; the console is still looked after
		fmt.Fprintf(s.d.stderr, "could not list the cirak user units (%v); check with cirak status\n", err)
		started, cerr := s.startConsoleIfDown(ctx)
		return started, cerr
	}
	var done []string
	var staleErr error
	for _, u := range units {
		if !u.Stale || u.Name == unitName {
			continue
		}
		if err := s.d.runner.Run(ctx, "systemctl", "--user", "restart", u.Name); err != nil {
			staleErr = fmt.Errorf("%s runs a replaced binary and could not be restarted (%v): run `systemctl --user restart %s`", u.Name, err, u.Name)
			break
		}
		fmt.Fprintf(s.d.stdout, "restarted %s (it ran the replaced binary)\n", u.Name)
		done = append(done, u.Name)
	}
	// CONSOLE-STAYS (#3126): a console that is installed, enabled and down (it ended without the manager's own stop) is started too, also after a stale unit that could not be restarted
	started, err := s.startConsoleIfDown(ctx)
	if staleErr != nil {
		if err != nil {
			staleErr = fmt.Errorf("%w; %v", staleErr, err)
		}
		return append(done, started...), staleErr
	}
	return append(done, started...), err
}

// unitLines are the per-unit lines of `cirak status` in the systemd user scope: current, or stale with the way out.
func (s *service) unitLines(ctx context.Context) {
	if s.kind(ctx) != serviceSystemdUser {
		return
	}
	units, err := s.cirakUnits(ctx)
	if err != nil {
		return
	}
	for _, u := range units {
		switch {
		case u.Stale:
			fmt.Fprintf(s.d.stdout, "stale: %s runs a replaced binary (installed: %s): run `cirak restart`\n", u.Name, version.Version())
		case u.Active && u.Checked:
			fmt.Fprintf(s.d.stdout, "unit %s: current\n", u.Name)
		case u.Active:
			fmt.Fprintf(s.d.stdout, "unit %s: active (binary not checked)\n", u.Name)
		}
	}
}
