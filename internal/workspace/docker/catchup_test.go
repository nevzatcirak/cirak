package docker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// BRANCH-CATCH-UP: the catch-up helper container and what the Bridge does with its answers.

func TestTheCatchUpHelperIsTheBundlesClosedContainerWithTheWorkTreeWritable(t *testing.T) {
	last, tip := strings.Repeat("a", 40), strings.Repeat("b", 40)
	b := BuildCatchUpBody(wsA, "bridge-1", "/srv/state", "img:1", "1000:1000", "/opt/apps", "a1", "feat/cirak-w1", last, tip)
	hc := b.HostConfig
	if hc.NetworkMode != "none" || !hc.ReadonlyRootfs || hc.CapDrop[0] != "ALL" || len(b.Env) != 0 || b.Labels["cirak.role"] != "export" {
		t.Errorf("%+v", b)
	}
	if !reflect.DeepEqual(b.Cmd, []string{WrapperPath, "catchup", "a1", "feat/cirak-w1", last, tip}) {
		t.Errorf("cmd %v", b.Cmd)
	}
	for _, m := range hc.Mounts {
		switch m.Target {
		case wsrun.ExportWork, wsrun.ExportScratch:
			if m.ReadOnly {
				t.Errorf("%s must be writable: %+v", m.Target, m)
			}
		default:
			if !m.ReadOnly {
				t.Errorf("%s must be read-only: %+v", m.Target, m)
			}
		}
	}
}

func TestCatchUpOutcomesAreTheHelpersExitCodes(t *testing.T) {
	src := filepath.Join(t.TempDir(), "in.bundle")
	_ = os.WriteFile(src, []byte("B"), 0o600)
	for code, want := range map[int]CatchUpOutcome{0: CatchUpMoved, wsrun.ExitCatchUpOwn: CatchUpOwn, wsrun.ExitCatchUpDirty: CatchUpDirty, wsrun.ExitBundleNoRepo: CatchUpNoRepo,
		wsrun.ExitBundleNoBranch: CatchUpNoBranch, wsrun.ExitBundleBadBase: CatchUpBadBase, wsrun.ExitCatchUpBadBundle: CatchUpBadBundle} {
		r := stoppedExportRig(t)
		r.p.bundleDir = t.TempDir()
		c := code
		r.d.CatchUp = func([]string, []map[string]any) int { return c }
		got, err := r.p.CatchUp(context.Background(), wsA, "a1", "feat/cirak-w1", strings.Repeat("a", 40), strings.Repeat("b", 40), src)
		if err != nil || got != want {
			t.Errorf("exit %d: %v, %v", code, got, err)
		}
	}
	r := stoppedExportRig(t)
	r.p.bundleDir = t.TempDir()
	r.d.CatchUp = func([]string, []map[string]any) int { return wsrun.ExitExportGitIgnoresOverrides }
	var we *workspace.Error
	if _, err := r.p.CatchUp(context.Background(), wsA, "a1", "feat/cirak-w1", strings.Repeat("a", 40), strings.Repeat("b", 40), src); !errors.As(err, &we) || we.Reason != workspace.ReasonExportUnverified {
		t.Errorf("%v", err)
	}
	r.d.CatchUp = func([]string, []map[string]any) int { return 99 }
	if _, err := r.p.CatchUp(context.Background(), wsA, "a1", "feat/cirak-w1", strings.Repeat("a", 40), strings.Repeat("b", 40), src); !errors.As(err, &we) || we.Reason != workspace.ReasonStorage {
		t.Errorf("an unknown code: %v", err)
	}
}

func TestCatchUpRefusesARunningWorkspaceAndRunsNoHelper(t *testing.T) {
	src := filepath.Join(t.TempDir(), "in.bundle")
	_ = os.WriteFile(src, []byte("B"), 0o600)
	run := newWorkRig(t, "work") // running
	called := false
	run.d.CatchUp = func([]string, []map[string]any) int { called = true; return 0 }
	var we *workspace.Error
	if _, err := run.p.CatchUp(context.Background(), wsA, "a1", "feat/cirak-w1", strings.Repeat("a", 40), strings.Repeat("b", 40), src); !errors.As(err, &we) || we.Reason != workspace.ReasonNotStopped || called {
		t.Errorf("running: %v (helper called: %v)", err, called)
	}
}

func TestCatchUpPutsTheBundleInAsTheOneRegularFileAndNeverThroughALink(t *testing.T) {
	dir, src := t.TempDir(), filepath.Join(t.TempDir(), "in.bundle")
	_ = os.WriteFile(src, []byte("BUNDLE"), 0o600)
	if err := putBundle(dir, src); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, wsrun.BundleFile)); err != nil || string(b) != "BUNDLE" {
		t.Errorf("%q %v", b, err)
	}
	if err := putBundle(dir, src); err == nil {
		t.Error("an existing file was written over")
	}
	link := filepath.Join(t.TempDir(), "link")
	_ = os.Symlink(src, link)
	if err := putBundle(t.TempDir(), link); err == nil {
		t.Error("a link was followed")
	}
	if err := putBundle(t.TempDir(), t.TempDir()); err == nil {
		t.Error("a directory was taken for a bundle")
	}
}
