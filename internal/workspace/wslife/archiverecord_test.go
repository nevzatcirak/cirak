package wslife

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ARCHIVE-DOWNLOAD (task #2723, D213): ArchiveAgent records WHICH agent the export is of, after the export verified and before anything is removed.

type fakeRecorder struct {
	w      *world
	err    error
	got    []ArchiveEntry
	gone   []string
	nextID string
}

func (f *fakeRecorder) Record(e ArchiveEntry) (string, error) {
	f.w.note("record " + e.Agent)
	if f.err != nil {
		return "", f.err
	}
	f.got = append(f.got, e)
	return f.nextID, nil
}

func (f *fakeRecorder) Forget(_ workspace.ID, id string) error {
	f.w.note("forget " + id)
	f.gone = append(f.gone, id)
	return nil
}

type factSess struct{ agentSess }

func (factSess) AgentFacts(_ workspace.ID, agent string) (string, string, string) {
	return "Fixed the menu of " + agent, "fix/menu", strings.Repeat("c", 40)
}

func stepsOf(w *world) string {
	var got []string
	for _, l := range w.log {
		if !strings.HasPrefix(l, "export") && !strings.HasPrefix(l, "audit") {
			got = append(got, l)
		}
	}
	return strings.Join(got, "|")
}

func TestAnArchiveIsRecordedAfterTheExportVerifiedAndBeforeAnythingIsRemoved(t *testing.T) {
	w, _ := archivable(t, workspace.StatusStopped)
	rec := &fakeRecorder{w: w, nextID: "0123456789ab"}
	w.m.d.Archives = rec
	r := w.recs[wsA]
	r.Binding = workspace.Binding{Project: "portfolio", Workspace: ""}
	w.recs[wsA] = r
	w.m.d.Sessions = factSess{agentSess{sess: sess{w}}}
	if err := w.m.ArchiveAgent(context.Background(), wsA, "a1"); err != nil {
		t.Fatal(err)
	}
	if got, want := stepsOf(w), "mark a1|source a1|record a1|archive a1|remove a1|end"; got != want {
		t.Errorf("steps %q, want %q", got, want)
	}
	if len(rec.got) != 1 {
		t.Fatalf("recorded %d", len(rec.got))
	}
	e := rec.got[0]
	if e.Workspace != string(wsA) || e.Project != "portfolio" || e.Name != "main" || e.Agent != "a1" || e.Stamp == "" || len(e.Receipt) != 64 || e.Files != 2 || e.Bytes <= 0 || e.At.IsZero() ||
		e.LastJob != "Fixed the menu of a1" || e.Branch != "fix/menu" || e.Published != strings.Repeat("c", 40) {
		t.Errorf("entry %+v", e)
	}
	if len(rec.gone) != 0 {
		t.Errorf("an archive that worked forgot its entry: %v", rec.gone)
	}
}

func TestAnArchiveThatCannotBeRecordedRemovesNothing(t *testing.T) {
	w, a := archivable(t, workspace.StatusStopped)
	w.m.d.Archives = &fakeRecorder{w: w, err: errors.New("disk")}
	err := w.m.ArchiveAgent(context.Background(), wsA, "a1")
	if err == nil {
		t.Fatal("an archive whose record could not be written went on")
	}
	if len(a.removed) != 0 || strings.Contains(stepsOf(w), "archive a1") || strings.Contains(stepsOf(w), "remove a1") {
		t.Errorf("something was removed or archived: %v", w.log)
	}
	if !strings.Contains(strings.Join(w.audit, "|"), "archive_record_failed") {
		t.Errorf("audit %v", w.audit)
	}
}

func TestAnArchiveThatFailsAfterItsRecordTakesTheEntryOutAgain(t *testing.T) {
	for name, mod := range map[string]func(w *world, a *fakeArchiver){
		"the removal fails": func(w *world, a *fakeArchiver) { a.removeErr = errors.New("busy") },
		"the sessions fail": func(w *world, a *fakeArchiver) { w.m.d.Sessions = agentSess{sess: sess{w}, err: errors.New("x")} },
	} {
		w, a := archivable(t, workspace.StatusStopped)
		rec := &fakeRecorder{w: w, nextID: "0123456789ab"}
		w.m.d.Archives = rec
		mod(w, a)
		if err := w.m.ArchiveAgent(context.Background(), wsA, "a1"); err == nil {
			t.Fatalf("%s: no error", name)
		}
		if len(rec.gone) != 1 || rec.gone[0] != "0123456789ab" {
			t.Errorf("%s: the entry of an archive that failed stays: %v", name, rec.gone)
		}
	}
}

func TestWithoutARecorderAnArchiveIsAsItWas(t *testing.T) {
	w, a := archivable(t, workspace.StatusStopped)
	if err := w.m.ArchiveAgent(context.Background(), wsA, "a1"); err != nil || len(a.removed) != 1 {
		t.Errorf("%v %v", err, a.removed)
	}
}
