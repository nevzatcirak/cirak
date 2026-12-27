package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
)

// WS-DELETE (task #1973, ADR-038 A14), slice 1: the production wiring of a removal. The lifecycle manager of the Bridge is manual (no timer dormants or deletes: D67 Q2), the removal's
// parts are installed when the harness and the overlay exist, and with no export source (the next slice) a removal is refused with a closed word and changes nothing.

func TestTheProductionLifecycleNeverGoesDormantOrDeletesOnATimer(t *testing.T) {
	r := newLifeRig(t, workspace.StatusStopped)
	ctx := context.Background()
	r.life.mgr.SetRemoval(wslifeRemovalForTest(r)) // every part present but the timers are off by construction
	r.advance(400 * 24 * time.Hour)
	if err := r.life.mgr.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if s, _ := r.d.Status(ctx, r.id); s != workspace.StatusStopped {
		t.Fatalf("a timer acted: %s", s)
	}
	if got := r.aud.all(); len(got) != 0 {
		t.Fatalf("audit lines of a timer: %v", got)
	}
}

// The days are not copied into the manager's configuration today (the lifecycle file's dormant_after_days and delete_after_days are read and unused), so a timer is off twice: by the
// missing days and by Manual. The second is the one that survives a later change to the first, and it is pinned by its source (the behaviour is wslife's own test).
func TestTheProductionManagerIsMadeManual(t *testing.T) {
	b, err := os.ReadFile("workspacelife.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "Manual: true, StartGuard: d.startGuard") {
		t.Error("the Bridge's lifecycle manager is not Manual: a timer could export, archive and delete (D67 Q2)")
	}
}

func TestRemovalIsRefusedInProductionUntilTheExportSourceExists(t *testing.T) {
	r := newLifeRig(t, workspace.StatusStopped)
	rt := &workspaceRuntime{life: r.life, state: r.state, artifactDir: "/var/lib/cirak/artifacts"}
	rt.installRemoval(func(context.Context) ([]claudecode.Session, map[string]string, error) { return nil, nil, nil }, &sessStore{archived: map[string]bool{}})
	err := r.life.mgr.Remove(context.Background(), r.id)
	var we *workspace.Error
	if err == nil || !asWorkspaceError(err, &we) || we.Reason != workspace.ReasonDeleteOff && we.Reason != workspace.ReasonExportOff {
		t.Fatalf("a removal without a source: %v", err)
	}
	if s, _ := r.d.Status(context.Background(), r.id); s != workspace.StatusStopped {
		t.Fatalf("status %s", s)
	}
	// nothing installed without a harness listing or an overlay
	(&workspaceRuntime{life: r.life}).installRemoval(nil, nil)
	(*workspaceRuntime)(nil).installRemoval(nil, nil)
}

func TestTheProvidersDeleteConfigIsOnlyAnArtifactDirectoryItWouldAccept(t *testing.T) {
	for name, c := range map[string]struct {
		state, art string
		ok         bool
	}{
		"a separate directory": {"/var/lib/cirak/ws-state", "/var/lib/cirak/artifacts", true},
		"none":                 {"/var/lib/cirak/ws-state", "", false},
		"relative":             {"/var/lib/cirak/ws-state", "artifacts", false},
		"the state directory":  {"/var/lib/cirak/ws-state", "/var/lib/cirak/ws-state", false},
		"inside the state":     {"/var/lib/cirak/ws-state", "/var/lib/cirak/ws-state/art", false},
		"containing the state": {"/var/lib/cirak/ws-state", "/var/lib/cirak", false},
		"not clean":            {"/var/lib/cirak/ws-state", "/var/lib/cirak/artifacts/", false},
	} {
		got := deleteConfigOf(workspace.Settings{StateDir: c.state, ArtifactDir: c.art})
		if (got != nil) != c.ok || (got != nil && got.ArtifactDir != c.art) {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func asWorkspaceError(err error, out **workspace.Error) bool {
	for e := err; e != nil; {
		if we, ok := e.(*workspace.Error); ok {
			*out = we
			return true
		}
		u, ok := e.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		e = u.Unwrap()
	}
	return false
}

func wslifeRemovalForTest(r *lifeRig) wslife.Removal {
	return wslife.Removal{Sessions: workspaceSessions{state: r.state, list: func(context.Context) ([]claudecode.Session, map[string]string, error) { return nil, nil, nil }, store: &sessStore{archived: map[string]bool{}}, principal: "operator"}, ArtifactDir: "/var/lib/cirak/artifacts"}
}

func TestTheRemovalGetsTheValidatedArtifactDirectoryOnly(t *testing.T) {
	if got := validArtifactDir(workspace.Settings{StateDir: "/var/lib/cirak/ws-state", ArtifactDir: "/var/lib/cirak/artifacts"}); got != "/var/lib/cirak/artifacts" {
		t.Errorf("%q", got)
	}
	for _, art := range []string{"", "artifacts", "/var/lib/cirak/ws-state/art", "/var/lib/cirak"} {
		if got := validArtifactDir(workspace.Settings{StateDir: "/var/lib/cirak/ws-state", ArtifactDir: art}); got != "" {
			t.Errorf("%q gave %q", art, got)
		}
	}
}

// WS-DELETE-2: with the provider present, the removal has its export source (the provider's helper container) and its deleter; a removal then no longer answers workspace_export_off (it goes on and is refused
// later, by what it finds: the workspace of this life rig is not the provider's). Without the source line it would answer workspace_export_off.
func TestInstallRemovalGivesTheProviderAsTheExportSourceAndTheDeleter(t *testing.T) {
	lr := newLifeRig(t, workspace.StatusStopped)
	e := newE2ERig(t, func(r *e2eRig) { r.artifacts = filepath.Join(filepath.Dir(r.state), "artifacts") })
	rt := &workspaceRuntime{life: lr.life, state: lr.state, artifactDir: e.artifacts, provider: e.p}
	rt.installRemoval(func(context.Context) ([]claudecode.Session, map[string]string, error) { return nil, nil, nil }, &sessStore{archived: map[string]bool{}})
	err := lr.life.mgr.Remove(context.Background(), lr.id)
	var we *workspace.Error
	if err != nil && asWorkspaceError(err, &we) && we.Reason == workspace.ReasonExportOff {
		t.Fatalf("the removal still answers %s: the provider was not installed as its export source", we.Reason)
	}
	if lr.life.artifactMax <= 0 {
		t.Errorf("the export's bound is %d", lr.life.artifactMax)
	}
}
