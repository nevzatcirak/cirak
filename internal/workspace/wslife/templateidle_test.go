package wslife

import (
	"context"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// LOGIN-L2 task #2193, part 1: a template's lifecycle.idle_stop_minutes was parsed and checked (10 to 1440) and never read: the idle stop used the lifecycle file's key alone. A template that
// names its own time now has it, for the workspaces made from it; a template that names none, and a workspace with no known template, keep the lifecycle file's.

func templateIdle(m map[string]int) func(string) int {
	return func(name string) int { return m[name] }
}

func TestATemplatesOwnIdleStopMinutesIsWhatItsWorkspacesUse(t *testing.T) {
	w := newWorld(t, Config{IdleStopMinutes: 60})
	w.m.d.TemplateIdleMinutes = templateIdle(map[string]int{"go-worker": 30})
	w.add(wsA, workspace.StatusRunning, 45*time.Minute) // quiet for 45 minutes: over the template's 30, under the lifecycle file's 60
	if err := w.m.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w.status_(wsA) != workspace.StatusStopped || w.has("stop") != 1 {
		t.Fatalf("the template's 30 minutes were not used: status %s log %v", w.status_(wsA), w.log)
	}
}

func TestATemplatesLongerIdleTimeKeepsItsWorkspaceRunningPastTheLifecycleFiles(t *testing.T) {
	w := newWorld(t, Config{IdleStopMinutes: 60})
	w.m.d.TemplateIdleMinutes = templateIdle(map[string]int{"go-worker": 240})
	w.add(wsA, workspace.StatusRunning, 2*time.Hour)
	if err := w.m.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w.status_(wsA) != workspace.StatusRunning || w.has("stop") != 0 {
		t.Fatalf("stopped before the template's 240 minutes: %v", w.log)
	}
	w.now = w.now.Add(3 * time.Hour) // 5 hours quiet in all
	if err := w.m.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w.status_(wsA) != workspace.StatusStopped {
		t.Fatalf("not stopped after the template's 240 minutes: %v", w.log)
	}
}

func TestATemplateThatNamesNoTimeAndAnUnknownTemplateKeepTheLifecycleFilesTime(t *testing.T) {
	for name, f := range map[string]func(string) int{
		"no function":      nil,
		"another template": templateIdle(map[string]int{"other": 10}),
		"zero":             templateIdle(map[string]int{"go-worker": 0}),
	} {
		w := newWorld(t, Config{IdleStopMinutes: 60})
		w.m.d.TemplateIdleMinutes = f
		w.add(wsA, workspace.StatusRunning, 45*time.Minute)
		if err := w.m.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
		if w.status_(wsA) != workspace.StatusRunning {
			t.Errorf("%s: stopped at 45 minutes although the lifecycle file says 60: %v", name, w.log)
		}
		w.now = w.now.Add(30 * time.Minute) // 75 minutes
		_ = w.m.Tick(context.Background())
		if w.status_(wsA) != workspace.StatusStopped {
			t.Errorf("%s: not stopped at 75 minutes: %v", name, w.log)
		}
	}
}

// The longer time of a run that left processes behind (D122) is still a floor, whatever a template says.
func TestATemplatesShortTimeDoesNotUndoTheLeftoverFloor(t *testing.T) {
	w := newWorld(t, Config{IdleStopMinutes: 60})
	w.m.d.TemplateIdleMinutes = templateIdle(map[string]int{"go-worker": 10})
	w.add(wsA, workspace.StatusRunning, time.Hour)
	w.act[wsA] = Activity{Left: 1}
	if err := w.m.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w.status_(wsA) != workspace.StatusRunning {
		t.Fatalf("a workspace with a process left behind was stopped at 60 minutes (floor %d): %v", LeftoverIdleMinutes, w.log)
	}
}
