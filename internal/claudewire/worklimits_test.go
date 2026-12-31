package claudewire

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
)

// LIMITS-IN-CONSOLE (D228): the harness asks the console's value with the PROJECT of the run's workspace, and only for a run that works; every other directory has the configured limits.
func TestTheHarnessAsksTheConsolesValueWithTheProjectOfTheWorkspaceOfTheRun(t *testing.T) {
	h, _, state := checkRig(t)
	ex, err := runner.New(runner.Config{History: &claudecode.Store{}, Locks: &runner.Locks{}, Spawner: runner.ExecSpawner{}, Wrapper: "/usr/bin/true", AllowedVersions: []string{"2.1.322"}, Tools: []string{"Read", "Glob", "Grep"}})
	if err != nil {
		t.Fatal(err)
	}
	h.ex = ex
	h.SetWorkspaces(func(context.Context) ([]WorkspaceDir, error) {
		return []WorkspaceDir{
			{ID: wsA, Work: filepath.Join(state, wsA, "work"), Claude: filepath.Join(state, wsA, "claude"), Root: "/srv/c/api", Project: "api", Layout: 1},
			{ID: wsC, Work: filepath.Join(state, wsC, "work"), Claude: filepath.Join(state, wsC, "claude"), Root: "/srv/go"}, // a workspace of no project
		}, nil
	})
	var asked []string
	h.SetWorkLimits(func(project string) (int, time.Duration) {
		asked = append(asked, project)
		if project == "api" {
			return 123, 2 * time.Hour
		}
		return 0, 0
	})
	a, c := filepath.Join(state, wsA, "work"), filepath.Join(state, wsC, "work")
	cfgT, cfgM := h.RunLimits("work")
	if cfgT < 1 || cfgM < 1 {
		t.Fatalf("configured work limits %d %d", cfgT, cfgM)
	}
	if turns, mins, console := h.RunLimitsOf(a+"/sub", "work"); turns != 123 || mins != 120 || !console {
		t.Errorf("a project's workspace: %d %d %v, want 123, 120 and the console's", turns, mins, console)
	}
	if turns, mins, console := h.RunLimitsOf(c+"/x", "work"); turns != cfgT || mins != cfgM || console {
		t.Errorf("a workspace of no project: %d %d %v, want the configured %d %d", turns, mins, console, cfgT, cfgM)
	}
	if turns, mins, console := h.RunLimitsOf("/srv/host/app", "work"); turns != cfgT || mins != cfgM || console {
		t.Errorf("a host directory: %d %d %v", turns, mins, console)
	}
	n := len(asked)
	readT, readM := h.RunLimits("read")
	if turns, mins, console := h.RunLimitsOf(a, "read"); turns != readT || mins != readM || console || len(asked) != n {
		t.Errorf("a read session: %d %d %v (asked %v)", turns, mins, console, asked)
	}
	h.SetWorkLimits(nil) // taken away: the configured limits again
	if turns, _, console := h.RunLimitsOf(a, "work"); turns != cfgT || console {
		t.Errorf("after nil: %d %v", turns, console)
	}
}
