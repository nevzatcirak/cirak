package wslife

import (
	"context"
	"reflect"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// WS-CLEAN: the Manager's clear holds the workspace's lock while the provider clears, and leaves an attempt and an outcome line

type fakeClearer struct {
	w      *world
	calls  int
	locked bool // the workspace's lock was held during the call
	err    error
}

func (f *fakeClearer) ClearCache(_ context.Context, id workspace.ID) error {
	f.calls++
	f.w.m.mu.Lock()
	l := f.w.m.locks[id]
	f.w.m.mu.Unlock()
	if l != nil && !l.TryLock() {
		f.locked = true
	} else if l != nil {
		l.Unlock()
	}
	return f.err
}

func TestTheClearOfACacheHoldsTheWorkspacesLockAndIsAudited(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusStopped, 0)
	c := &fakeClearer{w: w}
	w.m.d.Cache, w.m.d.Kind = c, "docker"
	w.audit = nil
	if err := w.m.ClearCache(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if c.calls != 1 || !c.locked {
		t.Fatalf("calls %d, under the lock %v", c.calls, c.locked)
	}
	if want := []string{"attempt clear_cache  clear_manual", "result clear_cache done clear_manual"}; !reflect.DeepEqual(w.audit, want) {
		t.Fatalf("audit %q", w.audit)
	}
}

func TestAFailedClearReturnsTheProvidersClosedReasonAndSaysClearFailed(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusStopped, 0)
	c := &fakeClearer{w: w, err: &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonStorage}}
	w.m.d.Cache, w.m.d.Kind = c, "docker"
	w.audit = nil
	wantReason(t, w.m.ClearCache(context.Background(), wsA), workspace.CodeUpstream, workspace.ReasonStorage)
	if want := []string{"attempt clear_cache  clear_manual", "result clear_cache failed clear_failed"}; !reflect.DeepEqual(w.audit, want) {
		t.Fatalf("audit %q", w.audit)
	}
}

func TestAClearWithoutAClearerOrOfAHostWorkspaceAsksNothing(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusStopped, 0)
	c := &fakeClearer{w: w}
	w.m.d.Cache, w.m.d.Kind = c, "host"
	w.audit = nil
	wantReason(t, w.m.ClearCache(context.Background(), wsA), workspace.CodeForbidden, workspace.ReasonHostWorkspace)
	w.m.d.Cache, w.m.d.Kind = nil, "docker"
	wantReason(t, w.m.ClearCache(context.Background(), wsA), workspace.CodeUpstream, workspace.ReasonUnavailable)
	if c.calls != 0 {
		t.Fatalf("the provider was asked %d times", c.calls)
	}
	if want := []string{"refused clear_cache refused host_workspace", "refused clear_cache refused clear_off"}; !reflect.DeepEqual(w.audit, want) {
		t.Fatalf("audit %q", w.audit)
	}
}

func TestAClearWhoseAttemptLineCannotBeWrittenAsksNothing(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusStopped, 0)
	c := &fakeClearer{w: w}
	w.m.d.Cache, w.m.d.Kind = c, "docker"
	w.auditErr = map[string]error{"attempt clear_cache": context.DeadlineExceeded}
	wantReason(t, w.m.ClearCache(context.Background(), wsA), workspace.CodeUpstream, workspace.ReasonUnavailable)
	if c.calls != 0 {
		t.Fatal("the cache was cleared without an attempt line")
	}
}
