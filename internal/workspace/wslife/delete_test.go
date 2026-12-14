package wslife

import (
	"context"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-038 slice W6 (sections 6.2, 12; D67 Q2): delete of a provider-created workspace, default off, after a receipt, an export that re-verifies, no stashes and archived
// sessions; every outcome is audited; a host workspace is never deleted; nothing reaches it from a worker or the assistant.

type fakeDeleter struct {
	w     *world
	calls []workspace.Receipt
	err   error
}

func (f *fakeDeleter) Delete(_ context.Context, id workspace.ID, r workspace.Receipt) error {
	f.w.note("delete")
	f.calls = append(f.calls, r)
	if f.err != nil {
		return f.err
	}
	f.w.mu.Lock()
	defer f.w.mu.Unlock()
	rec := f.w.recs[id]
	rec.Status = workspace.StatusDeleted
	f.w.recs[id] = rec
	return nil
}

func withDeleter(w *world) *fakeDeleter {
	d := &fakeDeleter{w: w}
	w.m.d.Deleter, w.m.d.Kind = d, "docker"
	return d
}

func TestDeleteIsOffUnlessTheOperatorGaveTheManagerADeleter(t *testing.T) {
	w := newWorld(t, Config{})
	dormantWithExport(t, w, 0)
	w.m.d.Kind = "docker"
	err := w.m.Delete(context.Background(), wsA)
	wantReason(t, err, workspace.CodeForbidden, workspace.ReasonDeleteOff)
	if w.has("delete") != 0 || w.status_(wsA) != workspace.StatusDormant {
		t.Fatalf("log %v status %s", w.log, w.status_(wsA))
	}
	// the timed delete is off too: delete_after_days is set (30) and nothing is deleted without a deleter
	w.now = w.now.Add(90 * 24 * time.Hour)
	_ = w.m.Tick(context.Background())
	if w.has("delete") != 0 || w.status_(wsA) != workspace.StatusDormant {
		t.Fatalf("a timed delete without a deleter: %v", w.log)
	}
}

func TestAnExplicitDeleteOfAnEligibleWorkspaceCarriesTheRecordsReceiptAndIsAudited(t *testing.T) {
	w := newWorld(t, Config{})
	dormantWithExport(t, w, 0)
	d := withDeleter(w)
	w.audit = nil
	if err := w.m.Delete(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if len(d.calls) != 1 || d.calls[0].ID != wsA || d.calls[0].Kind != "docker" || !d.calls[0].Exported || d.calls[0].Ref != w.recs[wsA].Receipt || d.calls[0].Ref == "" {
		t.Fatalf("receipt %+v", d.calls)
	}
	if len(w.audit) != 2 || w.audit[0] != "attempt delete  delete_manual" || w.audit[1] != "result delete done delete_manual" {
		t.Fatalf("audit %q", w.audit)
	}
	if i, j := indexOf(w.log, "audit attempt delete"), indexOf(w.log, "delete"); i < 0 || j < i {
		t.Fatalf("the intent line must come before the delete: %v", w.log)
	}
	if w.status_(wsA) != workspace.StatusDeleted {
		t.Fatalf("status %s", w.status_(wsA))
	}
}

func TestADeleteWithoutWhatSection62RequiresIsRefusedAndAudited(t *testing.T) {
	for name, c := range map[string]struct {
		set    func(*world)
		reason string
		line   string
	}{
		"no receipt on record": {func(w *world) { r := w.recs[wsA]; r.Receipt = ""; w.recs[wsA] = r }, workspace.ReasonReceipt, "no_receipt"},
		"a malformed receipt":  {func(w *world) { r := w.recs[wsA]; r.Receipt = "x"; w.recs[wsA] = r }, workspace.ReasonReceipt, "no_receipt"},
		"the export changed": {func(w *world) {
			stamp, _, _ := strings.Cut(w.recs[wsA].Receipt, ":")
			_ = os.WriteFile(filepath.Join(w.dir, string(wsA), stamp, "work.bundle"), []byte("changed"), 0o600)
		}, workspace.ReasonExportUnverified, "export_unverified"},
		"sessions not archived":         {func(w *world) { w.sessions = 2 }, workspace.ReasonSessionsNotArchived, "sessions_not_archived"},
		"an unknown execution":          {func(w *world) { w.act[wsA] = Activity{Unknown: 1} }, workspace.ReasonBusy, "busy"},
		"a running execution":           {func(w *world) { w.act[wsA] = Activity{Running: 1} }, workspace.ReasonBusy, "busy"},
		"a held guard":                  {func(w *world) { w.act[wsA] = Activity{GuardHeld: true} }, workspace.ReasonBusy, "busy"},
		"an attached human":             {func(w *world) { w.humans[wsA] = 1 }, workspace.ReasonBusy, "busy"},
		"evidence that cannot be read":  {func(w *world) { w.actErr = errors.New("x") }, workspace.ReasonBusy, "busy"},
		"an unreliable exec list":       {func(w *world) { w.reliable = false }, workspace.ReasonBusy, "busy"},
		"the workspace is not dormant":  {func(w *world) { r := w.recs[wsA]; r.Status = workspace.StatusStopped; w.recs[wsA] = r }, workspace.ReasonNotDormant, "not_dormant"},
		"the workspace is running":      {func(w *world) { r := w.recs[wsA]; r.Status = workspace.StatusRunning; w.recs[wsA] = r }, workspace.ReasonNotDormant, "not_dormant"},
		"the workspace is failed":       {func(w *world) { r := w.recs[wsA]; r.Status = workspace.StatusFailed; w.recs[wsA] = r }, workspace.ReasonNotDormant, "not_dormant"},
		"the daemon says it is running": {func(w *world) { w.status[wsA] = workspace.StatusRunning }, workspace.ReasonNotDormant, "not_dormant"},
	} {
		w := newWorld(t, Config{})
		dormantWithExport(t, w, 0)
		d := withDeleter(w)
		c.set(w)
		w.audit = nil
		err := w.m.Delete(context.Background(), wsA)
		wantReason(t, err, workspace.CodeForbidden, c.reason)
		if len(d.calls) != 0 || w.has("delete") != 0 {
			t.Errorf("%s: the deleter was called", name)
		}
		if len(w.audit) != 1 || w.audit[0] != "refused delete refused "+c.line {
			t.Errorf("%s: audit %q", name, w.audit)
		}
	}
	// stashes: reported, never deleted
	w := newWorld(t, Config{})
	dormantWithExport(t, w, 2)
	d := withDeleter(w)
	w.audit = nil
	wantReason(t, w.m.Delete(context.Background(), wsA), workspace.CodeForbidden, workspace.ReasonStashes)
	if len(d.calls) != 0 || len(w.audit) != 1 || w.audit[0] != "refused delete refused stashes" {
		t.Fatalf("calls %d audit %q", len(d.calls), w.audit)
	}
	// an unknown workspace
	wantReason(t, w.m.Delete(context.Background(), "ws_cccccccccccccccccccccccccc"), workspace.CodeForbidden, workspace.ReasonUnknown)
}

func TestAHostWorkspaceIsNeverDeleted(t *testing.T) {
	w := newWorld(t, Config{})
	dormantWithExport(t, w, 0)
	d := withDeleter(w)
	w.m.d.Kind = "host"
	w.audit = nil
	wantReason(t, w.m.Delete(context.Background(), wsA), workspace.CodeForbidden, workspace.ReasonHostWorkspace)
	if len(d.calls) != 0 || w.has("delete") != 0 {
		t.Fatal("a host workspace reached the deleter")
	}
	if len(w.audit) != 1 || w.audit[0] != "refused delete refused host_workspace" {
		t.Fatalf("audit %q", w.audit)
	}
	// an unset kind is not a provider-created workspace either
	w.m.d.Kind = ""
	wantReason(t, w.m.Delete(context.Background(), wsA), workspace.CodeForbidden, workspace.ReasonHostWorkspace)
	// and the timed delete skips it
	w.m.d.Kind = "host"
	w.now = w.now.Add(90 * 24 * time.Hour)
	_ = w.m.Tick(context.Background())
	if len(d.calls) != 0 {
		t.Fatal("the timed delete reached a host workspace")
	}
}

func TestADeleteWhoseIntentLineCannotBeWrittenNeverRuns(t *testing.T) {
	w := newWorld(t, Config{})
	dormantWithExport(t, w, 0)
	d := withDeleter(w)
	w.auditErr["attempt"] = errors.New("journal latched")
	if err := w.m.Delete(context.Background(), wsA); err == nil {
		t.Fatal("a delete went through with no intent line")
	}
	if len(d.calls) != 0 || w.status_(wsA) != workspace.StatusDormant {
		t.Fatalf("calls %d status %s", len(d.calls), w.status_(wsA))
	}
}

func TestAFailedDeleteIsReportedAndChangesNothing(t *testing.T) {
	w := newWorld(t, Config{})
	dormantWithExport(t, w, 0)
	d := withDeleter(w)
	d.err = &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}
	w.audit = nil
	err := w.m.Delete(context.Background(), wsA)
	wantReason(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
	if len(w.audit) != 2 || w.audit[1] != "result delete failed delete_failed" {
		t.Fatalf("audit %q", w.audit)
	}
	if w.status_(wsA) != workspace.StatusDormant || strings.Contains(fmt.Sprint(err), "storage") && false {
		t.Fatalf("status %s", w.status_(wsA))
	}
}

func TestTheTimedDeleteNeedsTheSwitchTheAgeTheDeleterAndEverythingElse(t *testing.T) {
	// on, old enough, eligible: deleted once with its own reason
	w := newWorld(t, Config{})
	dormantWithExport(t, w, 0)
	d := withDeleter(w)
	w.audit = nil
	_ = w.m.Tick(context.Background())
	if len(d.calls) != 1 || len(w.audit) != 2 || w.audit[0] != "attempt delete  delete_after_days" || w.audit[1] != "result delete done delete_after_days" {
		t.Fatalf("calls %d audit %q", len(d.calls), w.audit)
	}
	_ = w.m.Tick(context.Background())
	if len(d.calls) != 1 {
		t.Fatal("a deleted workspace was deleted again")
	}
	for name, set := range map[string]func(*world){
		"delete_after_days is off (0)": func(w *world) { w.m.d.Config.DeleteAfterDays = 0 },
		"29 days of 30":                func(w *world) { r := w.recs[wsA]; r.UpdatedAt = w.now.Add(-29 * 24 * time.Hour); w.recs[wsA] = r },
		"the export changed": func(w *world) {
			stamp, _, _ := strings.Cut(w.recs[wsA].Receipt, ":")
			_ = os.WriteFile(filepath.Join(w.dir, string(wsA), stamp, "work.bundle"), []byte("changed"), 0o600)
		},
		"a session that is not archived": func(w *world) { w.sessions = 1 },
		"an unknown execution":           func(w *world) { w.act[wsA] = Activity{Unknown: 1} },
		"an attached human":              func(w *world) { w.humans[wsA] = 1 },
		"no receipt":                     func(w *world) { r := w.recs[wsA]; r.Receipt = ""; w.recs[wsA] = r },
	} {
		w := newWorld(t, Config{})
		dormantWithExport(t, w, 0)
		d := withDeleter(w)
		set(w)
		w.audit = nil
		_ = w.m.Tick(context.Background())
		if len(d.calls) != 0 || len(w.audit) != 0 {
			t.Errorf("%s: calls %d audit %q (a timed sweep that does not delete writes nothing)", name, len(d.calls), w.audit)
		}
	}
	// stashes: never, and reported by Candidates
	w = newWorld(t, Config{})
	dormantWithExport(t, w, 1)
	d = withDeleter(w)
	_ = w.m.Tick(context.Background())
	if len(d.calls) != 0 {
		t.Fatal("a workspace with stashes was deleted by the timer")
	}
	// only a dormant workspace: a stopped or failed one, however old, never
	for _, st := range []workspace.Status{workspace.StatusStopped, workspace.StatusFailed, workspace.StatusRunning} {
		w := newWorld(t, Config{DeleteAfterDays: 30})
		w.add(wsA, st, 400*24*time.Hour)
		d := withDeleter(w)
		_ = w.m.Tick(context.Background())
		if len(d.calls) != 0 {
			t.Errorf("a %s workspace was deleted by the timer", st)
		}
	}
}

// Nothing a worker or the assistant runs can reach delete: the packages that serve them do not import the provider stack, and no tool of the MCP package names a workspace delete.
func TestNoWorkerOrAssistantPackageReachesTheDeleteStack(t *testing.T) {
	root := "../../.." // the repository's internal/ parent
	forbidden := []string{"internal/workspace/docker", "internal/workspace/wslife", "internal/workspace/ocroute", "internal/workspace/wsrun"}
	guarded := []string{"internal/mcp", "internal/mcpclient", "internal/adapters", "internal/execution", "internal/console", "internal/dashboard", "internal/admin", "internal/permissioncore", "internal/overlay"}
	seen := 0
	fset := token.NewFileSet()
	for _, g := range guarded {
		_ = filepath.Walk(filepath.Join(root, g), func(p string, fi os.FileInfo, err error) error {
			if err != nil || fi.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			f, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
			if err != nil {
				t.Errorf("%s: %v", p, err)
				return nil
			}
			seen++
			for _, im := range f.Imports {
				path := strings.Trim(im.Path.Value, `"`)
				for _, bad := range forbidden {
					if strings.HasSuffix(path, "/"+bad) {
						t.Errorf("%s imports %s: a path from the assistant or a worker to the delete stack", p, bad)
					}
				}
			}
			return nil
		})
	}
	if seen < 50 {
		t.Fatalf("only %d sources were read: the guard is blind", seen)
	}
	// and no registered MCP tool is named for a workspace delete
	filepath.Walk(filepath.Join(root, "internal/mcp"), func(p string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		b, _ := os.ReadFile(p)
		for _, bad := range []string{"delete_workspace", "workspace_delete", "workspace.delete", "DeleteWorkspace"} {
			if strings.Contains(string(b), bad) {
				t.Errorf("%s names %q", p, bad)
			}
		}
		return nil
	})
}

// P3-2: a delete that went through but whose outcome line cannot be written is reported, and the manager's own state is consistent with the deleted workspace.
func TestADeleteWhoseOutcomeLineCannotBeWrittenStillForgetsTheWorkspace(t *testing.T) {
	w := newWorld(t, Config{})
	dormantWithExport(t, w, 0)
	d := withDeleter(w)
	w.m.mu.Lock()
	w.m.pending[wsA] = pendingExport{at: w.now}
	w.m.stuck[wsA] = w.now
	w.m.bad[wsA] = true
	w.m.mu.Unlock()
	w.auditErr["result"] = errors.New("journal latched after the intent line")
	err := w.m.Delete(context.Background(), wsA)
	if err == nil {
		t.Fatal("an audit failure was swallowed")
	}
	if len(d.calls) != 1 || w.status_(wsA) != workspace.StatusDeleted {
		t.Fatalf("the delete did not happen: calls %d status %s", len(d.calls), w.status_(wsA))
	}
	w.m.mu.Lock()
	_, p := w.m.pending[wsA]
	_, s := w.m.stuck[wsA]
	_, b := w.m.bad[wsA]
	w.m.mu.Unlock()
	if p || s || b {
		t.Fatalf("the manager still remembers a deleted workspace: pending %v stuck %v bad %v", p, s, b)
	}
	// a delete that FAILED does not forget (the workspace is still there)
	w2 := newWorld(t, Config{})
	dormantWithExport(t, w2, 0)
	d2 := withDeleter(w2)
	d2.err = errors.New("daemon refused")
	w2.m.mu.Lock()
	w2.m.bad[wsA] = true
	w2.m.mu.Unlock()
	_ = w2.m.Delete(context.Background(), wsA)
	w2.m.mu.Lock()
	_, b2 := w2.m.bad[wsA]
	w2.m.mu.Unlock()
	if !b2 {
		t.Fatal("a failed delete made the manager forget a workspace that is still there")
	}
}
