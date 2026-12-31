package docker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// PUB-1: the bundle helper container and what the Bridge accepts of what it wrote.

func TestTheBundleHelperIsTheExportsClosedContainerWithTheBundleCommand(t *testing.T) {
	b := BuildBundleBody(wsA, "bridge-1", "/srv/state", "img:1", "1000:1000", "/opt/apps", "a1", "-", 99)
	hc := b.HostConfig
	if hc.NetworkMode != "none" || !hc.ReadonlyRootfs || hc.CapDrop[0] != "ALL" || len(b.Env) != 0 || b.Labels["cirak.role"] != "export" {
		t.Errorf("%+v", b)
	}
	if !reflect.DeepEqual(b.Cmd, []string{WrapperPath, "bundle", "a1", "-", "99"}) {
		t.Errorf("cmd %v", b.Cmd)
	}
	for _, m := range hc.Mounts {
		if m.Target == wsrun.ExportScratch && m.ReadOnly || m.Target != wsrun.ExportScratch && !m.ReadOnly {
			t.Errorf("mount %+v", m)
		}
	}
}

func TestABundleIsHandedOverOnlyWhenItIsTheOneRegularFile(t *testing.T) {
	for _, c := range []struct {
		name  string
		write func(scratch string)
		want  bool
	}{
		{"the one file", func(s string) { _ = os.WriteFile(filepath.Join(s, wsrun.BundleFile), []byte("B"), 0o600) }, true},
		{"an extra file", func(s string) {
			_ = os.WriteFile(filepath.Join(s, wsrun.BundleFile), []byte("B"), 0o600)
			_ = os.WriteFile(filepath.Join(s, "other"), []byte("x"), 0o600)
		}, false},
		{"a link", func(s string) { _ = os.Symlink("/etc/passwd", filepath.Join(s, wsrun.BundleFile)) }, false},
		{"over the bound", func(s string) { _ = os.WriteFile(filepath.Join(s, wsrun.BundleFile), make([]byte, 100), 0o600) }, false},
		{"nothing", func(string) {}, false},
	} {
		r := stoppedExportRig(t)
		scratch := t.TempDir()
		r.p.bundleDir = scratch
		r.d.Bundle = func([]string, []map[string]any) int { c.write(scratch); return 0 }
		used := ""
		out, err := r.p.Bundle(context.Background(), wsA, "a1", "-", 50, func(p string) error { used = p; return nil })
		if c.want != (err == nil && out == BundleMade && used == filepath.Join(scratch, wsrun.BundleFile)) {
			t.Errorf("%s: outcome %v, err %v, used %q", c.name, out, err, used)
		}
	}
}

func TestTheBundleOutcomesAreTheHelpersExitCodes(t *testing.T) {
	for code, want := range map[int]BundleOutcome{wsrun.ExitBundleNoRepo: BundleNoRepo, wsrun.ExitBundleNoBranch: BundleNoBranch, wsrun.ExitBundleNothingNew: BundleNothingNew, wsrun.ExitExportOverBound: BundleTooBig, wsrun.ExitBundleBadBase: BundleBadBase, wsrun.ExitBundleLayoutOne: BundleLayoutOne} {
		r := stoppedExportRig(t)
		c := code
		r.d.Bundle = func([]string, []map[string]any) int { return c }
		got, err := r.p.Bundle(context.Background(), wsA, "a1", "-", 50, func(string) error { t.Error("used"); return nil })
		if err != nil || got != want {
			t.Errorf("exit %d: %v, %v", code, got, err)
		}
	}
	r := stoppedExportRig(t)
	r.d.Bundle = func([]string, []map[string]any) int { return wsrun.ExitExportGitIgnoresOverrides }
	_, err := r.p.Bundle(context.Background(), wsA, "a1", "-", 50, func(string) error { return nil })
	var we *workspace.Error
	if !errors.As(err, &we) || we.Reason != workspace.ReasonExportUnverified {
		t.Errorf("%v", err)
	}
	run := newWorkRig(t, "work") // running; FREEZE (task #2749): it is paused for the helper, and a daemon that will not pause gives the answer of before
	run.d.FailOn = "POST " + pausePath(wsA, "pause")
	_, err = run.p.Bundle(context.Background(), wsA, "a1", "-", 50, func(string) error { return nil })
	if !errors.As(err, &we) || we.Reason != workspace.ReasonBusy {
		t.Errorf("running, a daemon that will not pause: %v", err)
	}
}
