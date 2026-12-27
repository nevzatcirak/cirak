package wslife

import (
	"context"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// FIX-2063 (ADR-038 A14 section 7c): a deleter that can mark a workspace as being removed (the Docker provider) is asked to, before the first step of Remove and for as long as it runs.

type markingDeleter struct {
	*fakeDeleter
	begun, ended int
	beginErr     error
}

func (m *markingDeleter) BeginRemoval(_ context.Context, _ workspace.ID) (func(), error) {
	m.w.note("mark")
	if m.beginErr != nil {
		return nil, m.beginErr
	}
	m.begun++
	return func() { m.ended++; m.w.note("unmark") }, nil
}

func markable(t *testing.T, st workspace.Status) (*world, *markingDeleter) {
	t.Helper()
	w, d := removable(t, st)
	md := &markingDeleter{fakeDeleter: d}
	w.m.d.Deleter = md
	return w, md
}

func TestTheMarkIsTakenBeforeTheStopAndHeldUntilTheDeleteIsDone(t *testing.T) {
	w, d := markable(t, workspace.StatusRunning)
	if err := w.m.Remove(context.Background(), wsA); err != nil {
		t.Fatalf("Remove: %v (%v)", err, w.log)
	}
	if d.begun != 1 || d.ended != 1 {
		t.Fatalf("begun %d ended %d", d.begun, d.ended)
	}
	mark, stop, export, del, unmark := indexOf(w.log, "mark"), indexOf(w.log, "stop"), indexOf(w.log, "export"), indexOf(w.log, "delete"), indexOf(w.log, "unmark")
	if mark < 0 || stop < mark || export < stop || del < export || unmark < del {
		t.Fatalf("the order is mark, stop, export, delete, unmark: %v", w.log)
	}
}

func TestTheMarkIsGivenBackWhateverTheRemovalEndsWith(t *testing.T) {
	for name, set := range map[string]func(*world){
		"stashes":      func(w *world) { w.src.stashes = 1 },
		"a held guard": func(w *world) { w.act[wsA] = Activity{GuardHeld: true} },
		"a failed delete": func(w *world) {
			w.m.d.Deleter.(*markingDeleter).err = &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}
		},
		"a deleted record": func(w *world) { r := w.recs[wsA]; r.Status = workspace.StatusDeleted; w.recs[wsA] = r },
	} {
		w, d := markable(t, workspace.StatusStopped)
		set(w)
		if err := w.m.Remove(context.Background(), wsA); err == nil {
			t.Errorf("%s: no refusal", name)
		}
		if d.begun != 1 || d.ended != 1 {
			t.Errorf("%s: begun %d ended %d", name, d.begun, d.ended)
		}
	}
}

func TestARemovalThatCannotMarkTheWorkspaceStopsNothingAndExportsNothing(t *testing.T) {
	w, d := markable(t, workspace.StatusRunning)
	d.beginErr = &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonBusy}
	w.audit = nil
	err := w.m.Remove(context.Background(), wsA)
	wantReason(t, err, workspace.CodeForbidden, workspace.ReasonBusy)
	for _, step := range []string{"stop", "export", "archive", "delete"} {
		if w.has(step) != 0 {
			t.Errorf("%s ran: %v", step, w.log)
		}
	}
	if w.status_(wsA) != workspace.StatusRunning || len(w.audit) == 0 || !strings.Contains(w.audit[len(w.audit)-1], "refused") {
		t.Errorf("status %s audit %q", w.status_(wsA), w.audit)
	}
}

func TestADeleterThatCannotMarkIsStillRemovedThrough(t *testing.T) {
	w, d := removable(t, workspace.StatusStopped)
	if err := w.m.Remove(context.Background(), wsA); err != nil || len(d.calls) != 1 {
		t.Fatalf("Remove: %v, deletes %d", err, len(d.calls))
	}
}
