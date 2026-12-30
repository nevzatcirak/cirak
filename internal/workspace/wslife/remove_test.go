package wslife

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// WS-DELETE (task #1973, ADR-038 A14): the operator's removal of a workspace. It is the existing transitions in one order, each with its own audit lines (reason operator_remove):
// stop (a running one), dormant (the export of 6.3 and the archive of the sessions), delete (the provider's, which re-verifies the export). It adds no rule: a refusal of any of them is a
// refusal of the removal, and what the export does not keep is the export's own list.

func removable(t *testing.T, st workspace.Status) (*world, *fakeDeleter) {
	t.Helper()
	w := newWorld(t, Config{})
	w.add(wsA, st, 5*time.Minute)
	return w, withDeleter(w)
}

func TestRemovingAStoppedWorkspaceExportsArchivesAndDeletesInThatOrder(t *testing.T) {
	w, d := removable(t, workspace.StatusStopped)
	w.audit = nil
	if err := w.m.Remove(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if w.status_(wsA) != workspace.StatusDeleted || len(d.calls) != 1 || d.calls[0].Ref == "" || d.calls[0].Ref != w.recs[wsA].Receipt {
		t.Fatalf("status %s calls %+v", w.status_(wsA), d.calls)
	}
	want := []string{"attempt dormant  operator_remove", "result dormant done operator_remove", "attempt delete  operator_remove", "result delete done operator_remove"}
	if strings.Join(w.audit, "|") != strings.Join(want, "|") {
		t.Fatalf("audit %q", w.audit)
	}
	i, j, k := indexOf(w.log, "export"), indexOf(w.log, "archive"), indexOf(w.log, "delete")
	if i < 0 || j < i || k < j {
		t.Fatalf("the order is export, archive, delete: %v", w.log)
	}
	if w.has("stop") != 0 {
		t.Errorf("a stopped workspace was stopped: %v", w.log)
	}
}

func TestRemovingARunningWorkspaceStopsItFirstUnderTheSameEvidence(t *testing.T) {
	w, _ := removable(t, workspace.StatusRunning)
	w.audit = nil
	if err := w.m.Remove(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if w.status_(wsA) != workspace.StatusDeleted {
		t.Fatalf("status %s %v", w.status_(wsA), w.log)
	}
	if len(w.audit) != 6 || w.audit[0] != "attempt stop  operator_remove" || w.audit[1] != "result stop done operator_remove" {
		t.Fatalf("audit %q", w.audit)
	}
	if indexOf(w.log, "stop") > indexOf(w.log, "export") {
		t.Fatalf("the stop comes before the export: %v", w.log)
	}
	// a running workspace with work in it is not stopped, and so not removed: nothing is lost to a click
	for name, set := range map[string]func(*world){
		"an execution": func(w *world) { w.act[wsA] = Activity{Running: 1} },
		"a held guard": func(w *world) { w.act[wsA] = Activity{GuardHeld: true} },
		"an attached":  func(w *world) { w.humans[wsA] = 1 },
		"unreadable":   func(w *world) { w.actErr = errors.New("boom") },
		"unreliable":   func(w *world) { w.reliable = false },
	} {
		w, d := removable(t, workspace.StatusRunning)
		set(w)
		w.audit = nil
		wantReason(t, w.m.Remove(context.Background(), wsA), workspace.CodeForbidden, workspace.ReasonBusy)
		if w.has("stop") != 0 || w.has("export") != 0 || len(d.calls) != 0 || w.status_(wsA) != workspace.StatusRunning {
			t.Errorf("%s: something ran: %v", name, w.log)
		}
		if len(w.audit) != 1 || w.audit[0] != "refused stop refused busy" { // the stop's own refusal is the removal's: one refused line
			t.Errorf("%s: audit %q", name, w.audit)
		}
	}
}

func TestRemovingADormantWorkspaceOnlyDeletesItAgainstItsExport(t *testing.T) {
	w := newWorld(t, Config{})
	dormantWithExport(t, w, 0)
	d := withDeleter(w)
	w.audit, w.log = nil, nil
	if err := w.m.Remove(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if w.has("export") != 0 || w.has("archive") != 0 || len(d.calls) != 1 || w.status_(wsA) != workspace.StatusDeleted {
		t.Fatalf("log %v calls %v", w.log, d.calls)
	}
	if len(w.audit) != 2 || w.audit[0] != "attempt delete  operator_remove" {
		t.Fatalf("audit %q", w.audit)
	}
}

func TestARemovalThatIsRefusedLeavesTheWorkspaceAsItWasWithOneRefusedLine(t *testing.T) {
	for name, c := range map[string]struct {
		set    func(*world)
		reason string
		line   string
		status workspace.Status
		code   string
	}{
		"stashes in the workspace":      {func(w *world) { w.src.stashes = 2 }, workspace.ReasonStashes, "stashes", workspace.StatusStopped, workspace.CodeForbidden},
		"sessions that did not move":    {func(w *world) { w.archiveErr = errors.New("boom") }, workspace.ReasonArchiveFailed, "archive_failed", workspace.StatusStopped, workspace.CodeUpstream},
		"an export that cannot be made": {func(w *world) { w.src.err = errors.New("boom") }, workspace.ReasonExportFailed, "export_failed", workspace.StatusStopped, workspace.CodeUpstream},
		"a held guard on a stopped one": {func(w *world) { w.act[wsA] = Activity{GuardHeld: true} }, workspace.ReasonBusy, "busy", workspace.StatusStopped, workspace.CodeForbidden},
		"the daemon says it still runs": {func(w *world) { w.status[wsA] = workspace.StatusRunning }, workspace.ReasonBusy, "not_stopped", workspace.StatusStopped, workspace.CodeForbidden},
		"a creating workspace":          {func(w *world) { r := w.recs[wsA]; r.Status = workspace.StatusCreating; w.recs[wsA] = r }, workspace.ReasonBusy, "not_ready", workspace.StatusCreating, workspace.CodeForbidden},
		"a deleted one (a tombstone)":   {func(w *world) { r := w.recs[wsA]; r.Status = workspace.StatusDeleted; w.recs[wsA] = r }, workspace.ReasonUnknown, "gone", workspace.StatusDeleted, workspace.CodeForbidden},
	} {
		w, d := removable(t, workspace.StatusStopped)
		c.set(w)
		w.audit = nil
		err := w.m.Remove(context.Background(), wsA)
		wantReason(t, err, c.code, c.reason)
		if len(d.calls) != 0 || w.status_(wsA) != c.status {
			t.Errorf("%s: delete called %d, status %s", name, len(d.calls), w.status_(wsA))
		}
		if len(w.audit) == 0 || !strings.Contains(w.audit[len(w.audit)-1], c.line) {
			t.Errorf("%s: audit %q", name, w.audit)
		}
	}
}

func TestRemovalIsOffUnlessTheWholeChainIsWired(t *testing.T) {
	for name, set := range map[string]func(*world){
		"no deleter":  func(w *world) { w.m.d.Deleter = nil },
		"no source":   func(w *world) { w.m.d.Source = nil },
		"no sessions": func(w *world) { w.m.d.Sessions = nil },
		"no artifact": func(w *world) { w.m.d.ArtifactDir = "" },
	} {
		w, d := removable(t, workspace.StatusStopped)
		set(w)
		reason := workspace.ReasonExportOff
		if name == "no deleter" {
			reason = workspace.ReasonDeleteOff
		}
		w.audit = nil
		wantReason(t, w.m.Remove(context.Background(), wsA), workspace.CodeForbidden, reason)
		if len(d.calls) != 0 || w.has("export") != 0 || w.status_(wsA) != workspace.StatusStopped || len(w.audit) != 1 {
			t.Errorf("%s: %v %q", name, w.log, w.audit)
		}
	}
	// a host workspace is never removed
	w, _ := removable(t, workspace.StatusStopped)
	w.m.d.Kind = "host"
	wantReason(t, w.m.Remove(context.Background(), wsA), workspace.CodeForbidden, workspace.ReasonHostWorkspace)
	// an id nobody knows
	w, _ = removable(t, workspace.StatusStopped)
	if err := w.m.Remove(context.Background(), "ws_zzzzzzzzzzzzzzzzzzzzzzzzzz"); err == nil {
		t.Error("an unknown workspace was removed")
	}
}

func TestAManualOnlyManagerNeverDormantsOrDeletesOnItsOwnButStillRemovesWhenAsked(t *testing.T) {
	w, d := removable(t, workspace.StatusStopped)
	w.m.d.Manual = true
	w.m.d.Config.DormantAfterDays, w.m.d.Config.DeleteAfterDays = 1, 7
	w.now = w.now.Add(90 * 24 * time.Hour)
	_ = w.m.Tick(context.Background())
	if w.has("export") != 0 || len(d.calls) != 0 || w.status_(wsA) != workspace.StatusStopped {
		t.Fatalf("a manual-only manager acted on a timer: %v", w.log)
	}
	if err := w.m.Remove(context.Background(), wsA); err != nil || w.status_(wsA) != workspace.StatusDeleted {
		t.Fatalf("remove: %v %s", err, w.status_(wsA))
	}
}

func TestTwoRemovalsOfOneWorkspaceExportItOnce(t *testing.T) {
	w, d := removable(t, workspace.StatusStopped)
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _ = w.m.Remove(context.Background(), wsA) }()
	}
	wg.Wait()
	if w.has("export") != 1 || len(d.calls) != 1 {
		t.Fatalf("export %d, delete %d: %v", w.has("export"), len(d.calls), w.log)
	}
}

func TestAManualManagerDoesNotSweepDeletesEitherWhileAnExplicitRemovalOfADormantOneWorks(t *testing.T) {
	w := newWorld(t, Config{})
	dormantWithExport(t, w, 0) // dormant for 40 days, delete_after_days 30
	d := withDeleter(w)
	w.m.d.Manual = true
	_ = w.m.Tick(context.Background())
	if len(d.calls) != 0 || w.status_(wsA) != workspace.StatusDormant {
		t.Fatalf("a timed delete ran on a manual manager: %v", w.log)
	}
	if err := w.m.Remove(context.Background(), wsA); err != nil || w.status_(wsA) != workspace.StatusDeleted {
		t.Fatalf("remove: %v %s", err, w.status_(wsA))
	}
}

// review #1983 P3-2: a provider whose delete is not configured (an artifact directory it refuses) is found out FIRST: nothing is stopped, exported or archived to end in "delete off".
type offDeleter struct{ fakeDeleter }

func (offDeleter) DeleteEnabled() bool { return false }

func TestARemovalWhoseProviderHasDeleteOffRefusesBeforeAnyStepRuns(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusRunning, 5*time.Minute)
	d := &offDeleter{fakeDeleter{w: w}}
	w.m.d.Deleter, w.m.d.Kind = d, "docker"
	w.audit = nil
	wantReason(t, w.m.Remove(context.Background(), wsA), workspace.CodeForbidden, workspace.ReasonDeleteOff)
	if w.has("stop") != 0 || w.has("export") != 0 || w.has("archive") != 0 || w.status_(wsA) != workspace.StatusRunning || len(w.audit) != 1 {
		t.Fatalf("something ran before the refusal: %v %q", w.log, w.audit)
	}
}

// review #1983 P3-4: a failed workspace (its compute is down) is removable like a stopped one.
func TestAFailedWorkspaceWhoseComputeIsDownCanBeRemoved(t *testing.T) {
	w, d := removable(t, workspace.StatusFailed)
	w.status[wsA] = workspace.StatusStopped // the daemon's word: nothing runs
	if err := w.m.Remove(context.Background(), wsA); err != nil || w.status_(wsA) != workspace.StatusDeleted || len(d.calls) != 1 {
		t.Fatalf("%v %s %v", err, w.status_(wsA), w.log)
	}
}

// FIX-OLD-REMOVE (#2760): each step that can fail a removal is told as itself; only a word that is none of them stays workspace_unavailable.
func TestEachStepThatFailsARemovalIsToldAsItselfAndAnythingElseIsUnavailable(t *testing.T) {
	for why, want := range map[string]string{"export_failed": workspace.ReasonExportFailed, "archive_failed": workspace.ReasonArchiveFailed, "record_failed": workspace.ReasonRecordFailed, "something_else": workspace.ReasonUnavailable} {
		wantReason(t, removeFailure(why), workspace.CodeUpstream, want)
	}
}
